//go:build unix

package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/coder/websocket"
	"github.com/xcrong/tree/internal/domain"
)

// parseAttachSize 解析握手 query 的 cols/rows：成对且双正才采用，缺一/非数字/非正整对忽略（返回 0,0），
// >1000 的钳制留给 clampDim；握手尺寸不占上行 sequence。
func parseAttachSize(r *http.Request) (int, int) {
	q := r.URL.Query()
	cols, errCols := strconv.Atoi(q.Get("cols"))
	rows, errRows := strconv.Atoi(q.Get("rows"))
	if errCols != nil || errRows != nil || cols <= 0 || rows <= 0 {
		return 0, 0
	}
	return cols, rows
}

// maxAttachedTerminalInstancesPerThread 是同 Thread 同时有 attach 的终端实例上限：
// 前端 tab/窗格数受 UI 约束（主区可连点新建），上限只防无限新建耗尽本机 PTY 进程，
// 超限在握手前明确拒绝而不是悄悄并进别人的 shell。
const maxAttachedTerminalInstancesPerThread = 16

// validTerminalSlot 只认前端命名空间实例键：主区 tab 为 tab:terminal:N（N 为递增序号），
// 右侧窗格为 right:main|2|3；其余（含缺省）一律非法，handler 直接拒绝、不回落主槽。
func validTerminalSlot(slot string) bool {
	if rest, ok := strings.CutPrefix(slot, "tab:"); ok {
		num, ok := strings.CutPrefix(rest, "terminal:")
		if !ok || num == "" || len(slot) > 48 {
			return false
		}
		for _, c := range num {
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	if rest, ok := strings.CutPrefix(slot, "right:"); ok {
		return rest == "main" || rest == "2" || rest == "3"
	}
	return false
}

// terminalFallbackWorkdir 收紧「无工作区」的终端回落口径：dir 非空原样返回；空时只有 Super 线程
// 回落临时工作区（它有意不绑 Branch/工作区，PTY 总得有个 cwd），其余仍返回空由调用方 400 拒绝。
// 不并入 resolveThreadWorkdir：git 等接口共用它，那里无工作区就该是空而不是临时目录。
func (s *Server) terminalFallbackWorkdir(id, dir string) string {
	if strings.TrimSpace(dir) != "" {
		return dir
	}
	if t, ok := s.eng.GetThreadMeta(id); ok && t.IsSuper() {
		return domain.TempWorkspaceDir()
	}
	return ""
}

// terminal 打开选中 Thread 工作区的常驻终端：GET /api/threads/{id}/terminal（WebSocket）。
// workdir 只从服务端 Thread 取（workspaces[0].Path），不信任 query，与 git 接口同口径；
// Super 线程无工作区（见 supertree.go）回落 domain.TempWorkspaceDir。
// 权限与 exec 工具一致：跑在启动用户的 OS 权限上，无额外审批。
//
// 一条 WS 只是终端实例的一个 attach：握手后 attach 到 slot 对应的常驻 shell（不同 slot 互不相干），
// WS 断开只 detach；shell 进程由终端管理器持有，空闲超时/Thread 删除/自身退出才回收。
func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	if err := terminalTrustCheck(r, s.allowRemote); err != nil {
		writeErr(w, r, http.StatusForbidden, err)
		return
	}
	id := r.PathValue("id")
	// slot 必填且只认命名空间键（见 validTerminalSlot）：非法直接拒绝，不回落任何已有实例——
	// 静默回落会把多个本应独立的终端并进同一 shell，正是历史共享 bug 的根源。
	slot := r.URL.Query().Get("slot")
	if !validTerminalSlot(slot) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("终端实例参数非法：slot 须为 tab:terminal:N 或 right:main|2|3"))
		return
	}
	key := terminalInstanceKey(id, slot)
	if !s.term.hasCapacityFor(id, key) {
		writeErr(w, r, http.StatusTooManyRequests, fmt.Errorf("该 Thread 活跃终端已达上限（%d）", maxAttachedTerminalInstancesPerThread))
		return
	}
	cols, rows := parseAttachSize(r)
	// 目录只按 threadId 解析；slot 只隔离实例键，不接受 query 指定的目录。
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	dir = s.terminalFallbackWorkdir(id, dir)
	if dir == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("该 Thread 没有工作区，无法打开终端"))
		return
	}
	// 临时工作区（TempWorkspaceDir）被 OS 清掉时幂等补建，避免 shell 启动报 chdir 不存在。
	if err := domain.EnsureWorkspacePath(dir); err != nil {
		writeErr(w, r, http.StatusInternalServerError, err)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Debug("终端 WebSocket 握手失败", "id", id, "err", err)
		return
	}
	defer conn.CloseNow()

	// ctx 只用于本 attach 的读写；cancel 会连同这条连接一起关，只在收尾调用。
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	sess, err := s.term.GetOrCreate(key, dir, cols, rows)
	if err != nil {
		writeExitDirect(ctx, conn, terminalExitMsg{Type: "exit", Code: 1, Error: err.Error()})
		return
	}
	a, err := sess.Attach(ctx, conn, cols, rows)
	if err != nil {
		slog.Debug("终端 attach 失败", "id", id, "err", err)
		return
	}
	defer sess.Detach(a)

	// 上行统一文本 JSON：write/resize 各带 sequence，服务端逐条回 ack。
	// 二进制帧不再作为按键（xterm onData/onBinary 都是字符串）；读循环阻塞在本 goroutine，
	// Thread 关闭时由 conn.Close 触发错误后自然退出。
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			slog.Debug("终端连接结束", "id", id, "err", err)
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg terminalMsg
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "claim":
			sess.Claim(a)
		case "write":
			sess.Write(a, msg.Sequence, msg.Data)
		case "resize":
			sess.Resize(a, msg.Sequence, msg.Cols, msg.Rows)
		}
	}
}
