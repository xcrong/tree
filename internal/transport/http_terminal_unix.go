//go:build unix

package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/coder/websocket"
)

// terminal 打开选中 Thread 工作区的常驻终端：GET /api/threads/{id}/terminal（WebSocket）。
// workdir 只从服务端 Thread 取（workspaces[0].Path），不信任 query，与 git 接口同口径。
// 权限与 exec 工具一致：跑在启动用户的 OS 权限上，无额外审批。
//
// 一条 WS 只是终端实例的一个 attach：握手后 attach 到按 threadId 常驻的 shell，WS 断开只 detach；
// shell 进程由终端管理器持有，空闲超时/Thread 删除/自身退出才回收。
func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	if err := terminalTrustCheck(r); err != nil {
		writeErr(w, r, http.StatusForbidden, err)
		return
	}
	id := r.PathValue("id")
	// 只认槽位 2/3（右侧面板分屏）；其余归主槽，避免任意 query 值造出无限实例键。
	slot := "main"
	if q := r.URL.Query().Get("slot"); q == "2" || q == "3" {
		slot = q
	}
	// 目录只按 threadId 解析；slot 只隔离实例键，不接受 query 指定的目录。
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("该 Thread 没有工作区，无法打开终端"))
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

	sess, err := s.term.GetOrCreate(id+"#"+slot, dir)
	if err != nil {
		writeExitDirect(ctx, conn, terminalExitMsg{Type: "exit", Code: 1, Error: err.Error()})
		return
	}
	a, err := sess.Attach(ctx, conn)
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
