//go:build unix

package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/creack/pty"
)

// 终端常驻实例：一个 threadId 对应一条常驻 shell（PTY 进程组），WebSocket 只是可插拔的 attach。
// 断开 WS 只 detach 不杀进程；新 attach 收 snapshot 重放屏幕；无 attach 空闲超时后回收。
//
// 帧约定（与 web/src/components/TerminalView.tsx 一致）：
//   - 上行只有文本 JSON：write/resize，各自带递增 sequence；服务端逐条回 ack（可带 refusal）。
//   - 下行的 ready/snapshot/state/ack/exit/output 都是文本 JSON；output 头后紧跟一帧二进制原文。
//   - snapshot 后的裸二进制帧是屏幕回放；实时输出必须带 output 头，便于客户端检测序号缺口。
//   - 所有下行帧经每 attach 的有界队列 + 单写 goroutine 发出，终端锁内只入队不做网络写。

const (
	terminalCols = 80
	terminalRows = 24
	// terminalExitTimeout 是收尾 exit 帧的写超时：客户端已断时不至于一直挂着。
	terminalExitTimeout = time.Second
	// terminalMaxWriteBytes 是单条 write data 的字节上限，超限回 ack too-large 且不写 PTY。
	terminalMaxWriteBytes = 16 << 10
	// terminalInputWindow 是 ready 帧通告的输入窗口（未确认输入字节数上限）。
	terminalInputWindow = 64 << 10
	// 发送队列上限：帧数或字节数任一超限即判定慢消费者，关该 attach（1013）。
	terminalMaxQueueFrames = 512
	terminalMaxQueueBytes  = 1 << 20
	// resize 钳制范围。
	terminalMaxDim = 1000
)

var errTerminalExited = errors.New("终端已退出")

// 上行文本帧：write 带 data，resize 带 cols/rows；sequence 每个 attach 从 1 递增。
type terminalMsg struct {
	Type     string `json:"type"`
	Sequence uint64 `json:"sequence"`
	Data     string `json:"data"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
}

type terminalExitMsg struct {
	Type  string `json:"type"`
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

type terminalStateMsg struct {
	Type     string `json:"type"`
	Writable bool   `json:"writable"`
}

type terminalSnapshotMsg struct {
	Type  string `json:"type"`
	Bytes int    `json:"bytes"`
}

// terminalReadyMsg 是 attach 首帧：通告输入窗口，sequence 固定 0（不占用输出序号）。
type terminalReadyMsg struct {
	Type        string `json:"type"`
	Sequence    uint64 `json:"sequence"`
	InputWindow int    `json:"inputWindow"`
}

// terminalAckMsg 逐条确认上行帧；refusal 非空表示拒绝（read-only/not-running/too-large）。
type terminalAckMsg struct {
	Type     string `json:"type"`
	Sequence uint64 `json:"sequence"`
	Refusal  string `json:"refusal,omitempty"`
}

// terminalOutputMsg 是实时输出头的文本帧，紧跟一帧二进制原文。
type terminalOutputMsg struct {
	Type     string `json:"type"`
	Sequence uint64 `json:"sequence"`
	Bytes    int    `json:"bytes"`
}

// downlinkFrame 是排队等待写出的单帧；typ + data 直接喂给 conn.Write。
type downlinkFrame struct {
	typ  websocket.MessageType
	data []byte
}

// shellCommand 取交互 shell：$SHELL 优先，回退 /bin/bash → /bin/sh。
func shellCommand() []string {
	for _, sh := range []string{os.Getenv("SHELL"), "/bin/bash", "/bin/sh"} {
		sh = strings.TrimSpace(sh)
		if sh == "" {
			continue
		}
		if fi, err := os.Stat(sh); err == nil && !fi.IsDir() {
			return []string{sh}
		}
	}
	return []string{"/bin/sh"}
}

// terminalExitCode 取子进程退出码：正常退出取真实码，被信号杀掉回 -1。
func terminalExitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code >= 0 {
			return code
		}
	}
	return -1
}

// terminalRingCap 读快照环形缓冲上限：默认 256KB，可用 TREE_TERM_RING_BYTES 覆盖（4KB~4MB）。
func terminalRingCap() int {
	const (
		def = 256 << 10
		min = 4 << 10
		max = 4 << 20
	)
	raw := os.Getenv("TREE_TERM_RING_BYTES")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// clampDim 把 resize 维度钳制到 1..1000。
func clampDim(n int) uint16 {
	if n < 1 {
		return 1
	}
	if n > terminalMaxDim {
		return terminalMaxDim
	}
	return uint16(n)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// ---------- 管理器 ----------

// terminalInstances 按 threadId 持有常驻终端实例。mu 只保护 instances 表；终端实例内部状态由终端实例自己的 mu 保护。
type terminalInstances struct {
	mu        sync.Mutex
	instances map[string]*terminalInstance
	idleTTL   time.Duration
	ringCap   int
	bus       *EventBus
	stopCtx   context.Context    // 服务停机（closeTerminal）时取消，watcher 随之退出
	stop      context.CancelFunc // 只被 closeTerminal 调一次（stopOnce 幂等）
	watchOnce sync.Once
	stopOnce  sync.Once
}

func (s *Server) initTerminal() {
	stopCtx, stop := context.WithCancel(context.Background())
	s.term = &terminalInstances{
		instances: map[string]*terminalInstance{},
		idleTTL:   2 * time.Hour,
		ringCap:   terminalRingCap(),
		bus:       s.bus,
		stopCtx:   stopCtx,
		stop:      stop,
	}
}

// closeTerminal 停 watcher 并关掉全部终端（进程退出路径，幂等）。
func (s *Server) closeTerminal() {
	m := s.term
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		if m.stop != nil {
			m.stop()
		}
	})
	m.mu.Lock()
	all := make([]*terminalInstance, 0, len(m.instances))
	for _, inst := range m.instances {
		all = append(all, inst)
	}
	m.instances = map[string]*terminalInstance{}
	m.mu.Unlock()
	for _, inst := range all {
		inst.closeWithCode(-1, "服务关闭")
	}
}

// ensureWatch 首次创建终端实例时才启动后台观察（thread.deleted 立即关闭 + 空闲回收），
// 避免没开过终端的测试/服务白留一个 goroutine。
func (m *terminalInstances) ensureWatch() {
	m.watchOnce.Do(func() {
		go m.watch()
	})
}

// watch 是终端的后台观察者：游标订阅事件（起点取当前 head，只关心此后的事件），
// thread.deleted 立即关闭该 Thread 的全部终端实例，每分钟 reapIdle 回收空闲实例；
// 服务停机（m.stopCtx 结束）即退出，单 goroutine 不留残留。
// Next 的等待窗口就是距下次回收的剩余时间：到点没事件就回收一轮再继续等，
// 不必另起泵 goroutine（事件流不断时也按钟回收，不被事件饿死）。
// 落后超过回放窗口（gap）时丢失的事件不影响正确性，重订即可：实例最迟由 reapIdle 回收。
func (m *terminalInstances) watch() {
	sub, _ := m.bus.SubscribeSince(m.bus.Head())
	defer func() { sub.Close() }()
	nextReap := time.Now().Add(time.Minute)
	for {
		wait, cancel := context.WithDeadline(m.stopCtx, nextReap)
		ev, gap, ok := sub.Next(wait)
		cancel()
		if gap {
			sub.Close()
			sub, _ = m.bus.SubscribeSince(m.bus.Head())
			continue
		}
		if !ok {
			if m.stopCtx.Err() != nil {
				return
			}
		} else if ev.Type == EventThreadDeleted && ev.ThreadID != "" {
			m.Close(ev.ThreadID)
		}
		if !time.Now().Before(nextReap) {
			m.reapIdle()
			nextReap = time.Now().Add(time.Minute)
		}
	}
}

func (m *terminalInstances) reapIdle() {
	now := time.Now()
	m.mu.Lock()
	var dead []*terminalInstance
	for id, s := range m.instances {
		s.mu.Lock()
		idle := len(s.attaches) == 0 && now.Sub(s.lastDetachAt) >= m.idleTTL
		s.mu.Unlock()
		if idle {
			dead = append(dead, s)
			delete(m.instances, id)
		}
	}
	m.mu.Unlock()
	for _, s := range dead {
		s.closeWithCode(-1, "终端空闲超时已回收")
	}
}

// terminalInstanceKey 是实例表键的唯一格式：<threadId>#<slot>，slot 为命名空间实例键
// （tab:terminal:N / right:main|2|3，合法性只在 handler 边界校验，表内键不透明）。
func terminalInstanceKey(threadID, slot string) string { return threadID + "#" + slot }

// hasCapacityFor 判断再 attach 到 key 是否会超同 Thread 活跃实例上限：只数有 attach 的实例，
// 已有活跃 attach 的同实例追加 attach 不占新额；关窗格/关 tab 的 detach 实例不占额，靠 idleTTL 回收。
func (m *terminalInstances) hasCapacityFor(threadID, key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	active := 0
	for k, inst := range m.instances {
		if !strings.HasPrefix(k, terminalInstanceKey(threadID, "")) {
			continue
		}
		inst.mu.Lock()
		n := len(inst.attaches)
		inst.mu.Unlock()
		if n == 0 {
			continue
		}
		if k == key {
			return true
		}
		active++
	}
	return active < maxAttachedTerminalInstancesPerThread
}

func (m *terminalInstances) GetOrCreate(id, dir string, cols, rows int) (*terminalInstance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureWatch()
	if s, ok := m.instances[id]; ok {
		s.mu.Lock()
		exited := s.exited
		s.mu.Unlock()
		if !exited {
			return s, nil
		}
	}
	s, err := startTerminalInstance(id, dir, m.ringCap, cols, rows)
	if err != nil {
		return nil, err
	}
	s.mgr = m
	m.instances[id] = s
	return s, nil
}

func (m *terminalInstances) Close(id string) {
	// thread.deleted 回收该 Thread 的全部实例槽位（键格式见 terminalInstanceKey），只精确匹配会漏掉分屏 shell。
	prefix := terminalInstanceKey(id, "")
	m.mu.Lock()
	var dead []*terminalInstance
	for key, s := range m.instances {
		if key == id || strings.HasPrefix(key, prefix) {
			dead = append(dead, s)
			delete(m.instances, key)
		}
	}
	m.mu.Unlock()
	for _, s := range dead {
		s.closeWithCode(-1, "Thread 已删除")
	}
}

// removeIfSame 只摘除自己持有的那条终端实例：终端退出比 GetOrCreate 换新的慢时，
// 不能把新终端实例误删。closeWithCode 接上它，避免已退出的终端实例残留到空闲回收。
func (m *terminalInstances) removeIfSame(s *terminalInstance) {
	m.mu.Lock()
	if m.instances[s.id] == s {
		delete(m.instances, s.id)
	}
	m.mu.Unlock()
}

// ---------- 终端实例 ----------

// terminalInstance 的 mu 保护 attaches/ring/exited/序号，并串行化所有入队与快照注册，
// 保证「ready→snapshot→二进制回放→state→实时输出」在同一终端实例内严格有序。
// 真正的网络写由每个 attach 的单写 goroutine 完成，mu 内绝不写网络。
type terminalInstance struct {
	id   string
	dir  string
	cmd  *exec.Cmd
	ptmx *os.File
	mgr  *terminalInstances

	mu           sync.Mutex
	attaches     []*terminalAttach
	ring         *outputRing
	exited       bool
	exitMsg      terminalExitMsg
	lastDetachAt time.Time

	ptyMu     sync.Mutex // 串行化 ptmx 写与 setsize（写权交接时可能短暂重叠），并保护 cols/rows 镜像
	cols      int
	rows      int
	waitOnce  sync.Once
	waitCode  int
	closeOnce sync.Once
}

// terminalAttach 是一条 WS 的输入窗口与发送队列。qMu 只保护队列字段；
// 队列的入队都在终端 mu 下进行，故 outSeq 也由终端 mu 保护。
type terminalAttach struct {
	conn *websocket.Conn
	ctx  context.Context

	qMu         sync.Mutex
	queue       []downlinkFrame
	queuedBytes int
	stopped     bool                 // detach 或慢消费者：写 goroutine 立即退出
	closeCode   websocket.StatusCode // 0=不主动关；非 0=排空队列后按此码关闭
	closeReason string
	qCond       *sync.Cond

	outSeq uint64 // 本 attach 的实时输出序号，从 1 递增（终端 mu 保护）
}

func startTerminalInstance(id, dir string, ringCap int, cols, rows int) (*terminalInstance, error) {
	// 出生尺寸优先用握手尺寸（双正才采用，>1000 由 clampDim 钳制），缺失时回落默认 80x24。
	birthCols, birthRows := terminalCols, terminalRows
	if cols > 0 && rows > 0 {
		birthCols = int(clampDim(cols))
		birthRows = int(clampDim(rows))
	}
	sh := shellCommand()
	cmd := exec.Command(sh[0], sh[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(birthCols), Rows: uint16(birthRows)})
	if err != nil {
		return nil, fmt.Errorf("启动 shell 失败：%w", err)
	}
	s := &terminalInstance{
		id:           id,
		dir:          dir,
		cmd:          cmd,
		ptmx:         ptmx,
		ring:         &outputRing{cap: ringCap},
		lastDetachAt: time.Now(),
		cols:         birthCols,
		rows:         birthRows,
	}
	go s.readLoop()
	return s, nil
}

func newTerminalAttach(conn *websocket.Conn, ctx context.Context) *terminalAttach {
	a := &terminalAttach{conn: conn, ctx: ctx}
	a.qCond = sync.NewCond(&a.qMu)
	return a
}

// enqueueLocked 原子入队一组帧：帧数或字节数任一超限则整组拒绝并标记停止。
// 调用方必须持终端 mu，保证与 attach 注册/快照的相对顺序。
func (a *terminalAttach) enqueueLocked(frames ...downlinkFrame) bool {
	a.qMu.Lock()
	defer a.qMu.Unlock()
	if a.stopped {
		return false
	}
	n := len(a.queue) + len(frames)
	bytes := a.queuedBytes
	for _, f := range frames {
		bytes += len(f.data)
	}
	// 空队列首批（attach 快照回放）允许超过字节上限：快照由环上限有界（最大 4MB），
	// 若按上限拒收大快照会静默丢回放；已有待发字节时仍按上限背压，慢消费者照常被摘除。
	if n > terminalMaxQueueFrames || (bytes > terminalMaxQueueBytes && a.queuedBytes > 0) {
		a.stopped = true
		a.qCond.Broadcast()
		return false
	}
	a.queue = append(a.queue, frames...)
	a.queuedBytes = bytes
	a.qCond.Signal()
	return true
}

// stopNow 丢弃队列并让写 goroutine 立即退出（detach/慢消费者）。
func (a *terminalAttach) stopNow() {
	a.qMu.Lock()
	a.stopped = true
	a.qCond.Broadcast()
	a.qMu.Unlock()
}

// closeAfterDrain 排空队列后由写 goroutine 按 code 关闭连接，保证 exit 帧先于关闭握手。
func (a *terminalAttach) closeAfterDrain(code websocket.StatusCode, reason string) {
	a.qMu.Lock()
	if !a.stopped {
		a.closeCode = code
		a.closeReason = reason
		a.qCond.Broadcast()
	}
	a.qMu.Unlock()
}

// writeLoop 是该 attach 唯一的网络写者：终端锁内只入队，这里在锁外串行写出。
func (a *terminalAttach) writeLoop() {
	for {
		a.qMu.Lock()
		for len(a.queue) == 0 && a.closeCode == 0 && !a.stopped {
			a.qCond.Wait()
		}
		if a.stopped {
			a.qMu.Unlock()
			return
		}
		if len(a.queue) == 0 {
			code, reason := a.closeCode, a.closeReason
			a.qMu.Unlock()
			_ = a.conn.Close(code, reason)
			return
		}
		f := a.queue[0]
		a.queue = a.queue[1:]
		a.queuedBytes -= len(f.data)
		a.qMu.Unlock()

		if err := a.conn.Write(a.ctx, f.typ, f.data); err != nil {
			return
		}
	}
}

func writeExitDirect(ctx context.Context, conn *websocket.Conn, msg terminalExitMsg) {
	b := mustJSON(msg)
	writeCtx, cancel := context.WithTimeout(ctx, terminalExitTimeout)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, b); err != nil {
		slog.Debug("终端退出帧写入失败", "err", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func (s *terminalInstance) writableOwner() *terminalAttach {
	if len(s.attaches) == 0 {
		return nil
	}
	return s.attaches[len(s.attaches)-1]
}

// Claim 把写权转给请求方 attach：前端非属主端按键/缩放时先 claim 再发数据帧（同一 WS 顺序保证 claim 先于 write 到达），
// 任意一端打字即可夺权，杜绝主槽双 attach 下非属主输入被静默拒绝。锁内只入队 state 帧，不写网络。
func (s *terminalInstance) Claim(a *terminalAttach) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return
	}
	idx := -1
	for i, x := range s.attaches {
		if x == a {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	prev := s.writableOwner()
	s.attaches = append(s.attaches[:idx], s.attaches[idx+1:]...)
	s.attaches = append(s.attaches, a)
	a.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: true})})
	if prev != nil && prev != a {
		prev.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: false})})
	}
}

// Attach 注册一条 WS：锁内注册 attach 并把 ready/snapshot/回放/state 一并入队，
// 启动 writeLoop 后解锁；readLoop 的实时广播也在同一把终端锁下入队，故帧序恒为
// ready→snapshot→二进制回放→state→实时输出，锁内不做任何网络写（慢客户端只堵自己队列）。
func (s *terminalInstance) Attach(ctx context.Context, conn *websocket.Conn, cols, rows int) (*terminalAttach, error) {
	a := newTerminalAttach(conn, ctx)
	s.mu.Lock()
	if s.exited {
		msg := s.exitMsg
		s.mu.Unlock()
		writeExitDirect(ctx, conn, msg)
		return nil, errTerminalExited
	}
	snap := s.ring.Snapshot()
	prev := s.writableOwner()
	s.attaches = append(s.attaches, a)
	frames := []downlinkFrame{
		{websocket.MessageText, mustJSON(terminalReadyMsg{Type: "ready", Sequence: 0, InputWindow: terminalInputWindow})},
		{websocket.MessageText, mustJSON(terminalSnapshotMsg{Type: "snapshot", Bytes: len(snap)})},
	}
	if len(snap) > 0 {
		frames = append(frames, downlinkFrame{websocket.MessageBinary, snap})
	}
	frames = append(frames, downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: true})})
	if !a.enqueueLocked(frames...) {
		// 新 attach 队列为空、帧数远低于上限，入队失败只可能是未预期的背压状态：摘除注册交调用方关连，
		// 不把已停的 attach 留在表里等广播。
		s.attaches = s.attaches[:len(s.attaches)-1]
		s.mu.Unlock()
		a.stopNow()
		return nil, fmt.Errorf("终端 attach 入队失败")
	}
	if prev != nil {
		prev.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: false})})
	}
	// 入队成功后、启动写者前定尺寸（仍持 s.mu，ptyMu 为内层锁，与既有锁序一致）：
	// SIGWINCH 触发的重绘会被后续 readLoop 广播排到 snapshot/state 之后，入队失败分支绝不走到这里。
	if cols > 0 && rows > 0 {
		s.setSize(cols, rows)
	}
	go a.writeLoop()
	s.mu.Unlock()
	return a, nil
}

func (s *terminalInstance) Detach(a *terminalAttach) {
	s.mu.Lock()
	idx := -1
	for i, x := range s.attaches {
		if x == a {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return
	}
	wasWritable := s.writableOwner() == a
	s.attaches = append(s.attaches[:idx], s.attaches[idx+1:]...)
	s.lastDetachAt = time.Now()
	// 终端正在退出时让写 goroutine 排空 exit 帧再关，别在这里掐断。
	if !s.exited {
		a.stopNow()
		if wasWritable {
			if nw := s.writableOwner(); nw != nil {
				nw.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: true})})
			}
		}
	}
	s.mu.Unlock()
}

// Write 校验写权/运行状态/长度后回 ack；校验通过才写 PTY。PTY 写在锁外，避免阻塞广播。
func (s *terminalInstance) Write(a *terminalAttach, seq uint64, data string) {
	s.mu.Lock()
	refusal := s.admitLocked(a)
	if refusal == "" && len(data) > terminalMaxWriteBytes {
		refusal = "too-large"
	}
	a.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalAckMsg{Type: "ack", Sequence: seq, Refusal: refusal})})
	s.mu.Unlock()
	if refusal != "" {
		return
	}
	s.ptyMu.Lock()
	if _, err := s.ptmx.Write([]byte(data)); err != nil {
		slog.Debug("终端写 PTY 失败", "id", s.id, "err", err)
	}
	s.ptyMu.Unlock()
}

// setSize 钳制后与镜像相同直接返回（同尺寸重复 resize 不再触发 SIGWINCH 重绘），
// 不同才 Setsize 并更新镜像；ptyMu 同时保护镜像与 ptmx 写，调用方不得持 ptyMu。
func (s *terminalInstance) setSize(cols, rows int) {
	c, r := int(clampDim(cols)), int(clampDim(rows))
	s.ptyMu.Lock()
	defer s.ptyMu.Unlock()
	if s.cols == c && s.rows == r {
		return
	}
	if err := pty.Setsize(s.ptmx, &pty.Winsize{Cols: uint16(c), Rows: uint16(r)}); err != nil {
		slog.Debug("终端设置 PTY 尺寸失败", "id", s.id, "err", err)
		return
	}
	s.cols, s.rows = c, r
}

// Resize 校验后先回 ack，再经 setSize 钳制到 1..1000 并应用尺寸（同尺寸由镜像去重）。
func (s *terminalInstance) Resize(a *terminalAttach, seq uint64, cols, rows int) {
	s.mu.Lock()
	refusal := s.admitLocked(a)
	a.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalAckMsg{Type: "ack", Sequence: seq, Refusal: refusal})})
	s.mu.Unlock()
	if refusal != "" {
		return
	}
	s.setSize(cols, rows)
}

// admitLocked 返回非空 refusal 表示拒绝；调用方持终端 mu。
func (s *terminalInstance) admitLocked(a *terminalAttach) string {
	if s.exited {
		return "not-running"
	}
	if s.writableOwner() != a {
		return "read-only"
	}
	return ""
}

func (s *terminalInstance) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...) // buf 复用，入队前必须拷贝
			var slow []*terminalAttach
			s.mu.Lock()
			if !s.exited {
				s.ring.Write(chunk)
				oldWritable := s.writableOwner()
				kept := s.attaches[:0]
				for _, a := range s.attaches {
					a.outSeq++
					header := mustJSON(terminalOutputMsg{Type: "output", Sequence: a.outSeq, Bytes: len(chunk)})
					if a.enqueueLocked(
						downlinkFrame{websocket.MessageText, header},
						downlinkFrame{websocket.MessageBinary, chunk},
					) {
						kept = append(kept, a)
					} else {
						slow = append(slow, a)
					}
				}
				s.attaches = kept
				if len(slow) > 0 {
					s.lastDetachAt = time.Now()
					for _, a := range slow {
						if a == oldWritable {
							if nw := s.writableOwner(); nw != nil {
								nw.enqueueLocked(downlinkFrame{websocket.MessageText, mustJSON(terminalStateMsg{Type: "state", Writable: true})})
							}
							break
						}
					}
				}
			}
			s.mu.Unlock()
			// 慢消费者按 1013 关闭，只影响这一条 attach；关连接带握手，放后台。
			for _, a := range slow {
				go func(a *terminalAttach) {
					_ = a.conn.Close(websocket.StatusTryAgainLater, "输出缓冲超限，请重连")
				}(a)
			}
		}
		if err != nil {
			break
		}
	}
	s.closeWithCode(s.wait(), "")
}

func (s *terminalInstance) wait() int {
	s.waitOnce.Do(func() {
		if err := s.cmd.Wait(); err != nil {
			s.waitCode = terminalExitCode(err)
		}
	})
	return s.waitCode
}

// closeWithCode 只生效一次：摘注册表→排空 exit 帧后关各 attach→杀进程组→回收 PTY/Wait。
// 每 attach 的写 goroutine 负责把 exit 帧写完再握手工关，故这里不用自己写网络。
func (s *terminalInstance) closeWithCode(code int, reason string) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.exited = true
		s.exitMsg = terminalExitMsg{Type: "exit", Code: code, Error: reason}
		exitFrame := downlinkFrame{websocket.MessageText, mustJSON(s.exitMsg)}
		for _, a := range s.attaches {
			a.enqueueLocked(exitFrame)
			a.closeAfterDrain(websocket.StatusNormalClosure, "")
		}
		s.mu.Unlock()

		if s.mgr != nil {
			s.mgr.removeIfSame(s)
		}
		if s.cmd.Process != nil {
			_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = s.ptmx.Close()
		s.wait()
	})
}

// ---------- 输出环形缓冲 ----------

// outputRing 保留最近 cap 字节原始 PTY 输出。访问方（Attach/readLoop）都持终端 mu，故无内部锁。
// dropped>0 表示开头被裁过：此时快照起点未必落在 UTF-8 边界，回放前先剥掉残缺首字节。
type outputRing struct {
	buf     []byte
	cap     int
	dropped int
}

func (r *outputRing) Write(p []byte) {
	if len(p) > r.cap {
		p = p[len(p)-r.cap:]
	}
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.cap {
		cut := len(r.buf) - r.cap
		r.buf = append([]byte(nil), r.buf[cut:]...)
		r.dropped += cut
	}
}

func (r *outputRing) Snapshot() []byte {
	b := r.buf
	if r.dropped > 0 {
		b = trimUTF8Prefix(b)
	}
	return append([]byte(nil), b...)
}

// trimUTF8Prefix 丢掉开头不完整的 UTF-8 字节，保证回放首帧不把残缺字节喂给 xterm。
func trimUTF8Prefix(b []byte) []byte {
	for len(b) > 0 {
		_, size := utf8.DecodeRune(b)
		if size == 1 && b[0] >= utf8.RuneSelf {
			b = b[1:]
			continue
		}
		return b
	}
	return nil
}
