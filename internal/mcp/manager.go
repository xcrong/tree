package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/version"
)

// connectTimeout 是单服务器连接（含握手 + 工具列表拉取）的上限。
const connectTimeout = 15 * time.Second

// StartBudget 返回整次 Start 的父预算：Start 顺序连接各 enabled 服务器、每台各给
// connectTimeout，所以总预算必须随 enabled 台数线性放开。旧值写死 30s 时，≥3 台慢服务器
// 就会让靠后的在起跑前被父 ctx 掐死（per-server 15s 还没用完就先撞总预算）。
// 末尾多留半个 connectTimeout 给握手后的注册/收尾；无 enabled 服务器时回 connectTimeout。
func StartBudget(cfgs []ServerConfig) time.Duration {
	n := 0
	for _, cfg := range cfgs {
		if cfg.Enabled {
			n++
		}
	}
	if n < 1 {
		n = 1
	}
	return time.Duration(n)*connectTimeout + connectTimeout/2
}

// callTimeout 是 Handler 内单次工具调用的上限（引擎调用超时口径）。
const callTimeout = 90 * time.Second

// errTruncateLen 截断写入 ServerStatus.Error 的错误文本上限。
const errTruncateLen = 500

// ToolStatus 是服务器一个已注册远程工具的只读展示信息（无 HTTP tag，
// 由 transport 逐字段拷入自己的 DTO 后下发）。
type ToolStatus struct {
	RegisteredName string
	RemoteName     string
	Description    string
	ReadOnly       bool
}

// ServerStatus 是单服务器在启动后呈现的只读状态快照；
// Connected 为 false 时 Error 非空（截断至 500 字，永不含 header 值）。
// HTTP 契约由 transport 侧 MCPServerDTO 持有，本结构不携带 json tag。
type ServerStatus struct {
	ID        string
	URL       string
	Enabled   bool
	Connected bool
	Error     string
	Tools     []ToolStatus
}

// serverConn 持有单服务器连接与其串行槽（同一连接调用串行化）。
type serverConn struct {
	cfg     ServerConfig
	session *sdkmcp.ClientSession
	// sem 是容量 1 的信号量（替代不可取消的 Mutex）：等锁时响应 ctx。
	// 用 Mutex 时父 ctx 已取消也要等前序调用跑完（最长 callTimeout=90s）才返回。
	sem chan struct{}
}

func newServerConn(cfg ServerConfig, session *sdkmcp.ClientSession) *serverConn {
	return &serverConn{cfg: cfg, session: session, sem: make(chan struct{}, 1)}
}

// acquire 抢同一连接的串行槽：ctx 取消/超时即返回 false（调用方立刻回错，不空等）。
func (c *serverConn) acquire(ctx context.Context) bool {
	select {
	case c.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *serverConn) release() { <-c.sem }

// Manager 持有全部远程 MCP 连接与状态快照；工具经 Handler 闭包回调本管理器。
// gen 为启动代次：Close 与每次 Start 均递增，旧代次的连接窗口不得再装入连接或状态。
type Manager struct {
	mu            sync.RWMutex
	statuses      []ServerStatus
	conns         map[string]*serverConn
	readOnlyTools map[string]map[string]bool // serverID -> 无 Annotations 时按只读兜底的工具名（启动层注入）
	closed        bool
	gen           uint64
}

// SetServerReadOnlyTools 注入某服务器无 Annotations 时的只读兜底名单（启动层按厂商预置调用）。
func (m *Manager) SetServerReadOnlyTools(serverID string, tools ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readOnlyTools == nil {
		m.readOnlyTools = map[string]map[string]bool{}
	}
	set := m.readOnlyTools[serverID]
	if set == nil {
		set = map[string]bool{}
		m.readOnlyTools[serverID] = set
	}
	for _, name := range tools {
		set[name] = true
	}
}

// NewManager 新建空管理器。
func NewManager() *Manager {
	return &Manager{conns: map[string]*serverConn{}}
}

// ListServerStatuses 返回状态快照副本（供 transport GET /api/mcp/servers 转换）。
func (m *Manager) ListServerStatuses() []ServerStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ServerStatus, len(m.statuses))
	for i, s := range m.statuses {
		s.Tools = append([]ToolStatus(nil), s.Tools...)
		out[i] = s
	}
	return out
}

// namespaceOf 返回服务器命名空间及别名：注册名 mcp_<server>_<tool> 对应
// namespace=mcp_<server>，别名 <server> 与 pi 风格 mcp__<server>。
// 描述与 instructions 尽量取 server initialize  handshake 提供的信息。
func namespaceOf(cfg ServerConfig, session *sdkmcp.ClientSession) tools.ToolNamespace {
	ns := tools.ToolNamespace{
		Name:        "mcp_" + sanitizeName(cfg.ID),
		Aliases:     []string{cfg.ID, "mcp__" + sanitizeName(cfg.ID)},
		Description: "MCP server " + cfg.ID,
	}
	if session != nil {
		if init := session.InitializeResult(); init != nil {
			if text := strings.TrimSpace(init.Instructions); text != "" {
				ns.Instructions = text
				ns.Description = serverSummary(text, init.ServerInfo)
			} else if init.ServerInfo != nil && strings.TrimSpace(init.ServerInfo.Name) != "" {
				ns.Description = strings.TrimSpace(init.ServerInfo.Name)
			}
		}
	}
	return ns
}

// serverSummary 取 instructions 首个有内容的非标题行作为 namespace 一行摘要（仿 pi mcpServerSummary）。
func serverSummary(instructions string, info *sdkmcp.Implementation) string {
	lines := strings.Split(instructions, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasSuffix(trimmed, ":") {
			return trimmed
		}
	}
	if info != nil && strings.TrimSpace(info.Name) != "" {
		return strings.TrimSpace(info.Name)
	}
	return ""
}

// RegisterPendingNamespaces 在连接开始前登记所有 enabled 服务器的 pending namespace，
// 让脚本在服务器仍连接时即可按名调用其工具（等待最多 60s），不阻塞其它脚本逻辑。
func (m *Manager) RegisterPendingNamespaces(cfgs []ServerConfig, reg *tools.Registry) {
	if reg == nil {
		return
	}
	for _, cfg := range cfgs {
		if !cfg.Enabled {
			continue
		}
		reg.RegisterPending(namespaceOf(cfg, nil))
	}
}

// beginStart 开启一次启动代次：Close 后可再次 Start，但先前代次的安装一律失效。
func (m *Manager) beginStart() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = false
	m.gen++
	return m.gen
}

// active 判定启动代次是否仍是当前有效代次（未关闭且未被后续 Start/Close 取代）。
func (m *Manager) active(gen uint64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return !m.closed && m.gen == gen
}

// installConn 在 m.mu 内复核代次后装入连接与状态；已关闭或代次过期时返回 false，
// 调用方须立即关闭 conn 并丢弃其工具与状态。
func (m *Manager) installConn(gen uint64, cfg ServerConfig, conn *serverConn, st ServerStatus) (*serverConn, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.gen != gen {
		return nil, false
	}
	old := m.conns[cfg.ID]
	if m.conns == nil {
		m.conns = map[string]*serverConn{}
	}
	m.conns[cfg.ID] = conn
	m.statuses = append(m.statuses, st)
	return old, true
}

// Start 逐个连接 enabled 服务器并把远程工具注册进 reg。
// 单服务器失败只记 ServerStatus.Error 并继续下一个；已占用注册名跳过并 warn。
// reg 为 nil 时只连不注册（单测裸用亦安全）。
func (m *Manager) Start(ctx context.Context, cfgs []ServerConfig, reg *tools.Registry) {
	gen := m.beginStart()
	m.RegisterPendingNamespaces(cfgs, reg)
	pendings := map[string]*tools.PendingNamespace{}
	if reg != nil {
		for _, p := range reg.PendingNamespaces() {
			for _, alias := range p.Namespace.Aliases {
				if alias != "" {
					pendings[alias] = p
				}
			}
		}
	}
	resolve := func(cfg ServerConfig, err error) {
		if reg == nil || !m.active(gen) {
			return
		}
		for _, alias := range namespaceOf(cfg, nil).Aliases {
			if p := pendings[alias]; p != nil {
				reg.ResolvePending(p, err)
				break
			}
		}
	}
	active := make(map[string]bool, len(cfgs))
	for _, cfg := range cfgs {
		if cfg.Enabled {
			active[cfg.ID] = true
		}
	}
	m.mu.Lock()
	if m.closed || m.gen != gen {
		m.mu.Unlock()
		return
	}
	prevStatuses := m.statuses
	m.statuses = nil
	if m.conns == nil {
		m.conns = map[string]*serverConn{}
	}
	stale := map[string]*serverConn{}
	for id, c := range m.conns {
		if !active[id] {
			stale[id] = c
			delete(m.conns, id)
		}
	}
	m.mu.Unlock()

	// 差量清理：配置移除或禁用的服务器先关连接、清工具与 pending，
	// 防止注册表残留指向已关闭 session 的旧 Handler。
	removed := map[string]bool{}
	for id := range stale {
		removed[id] = true
	}
	for _, st := range prevStatuses {
		if !active[st.ID] && len(st.Tools) > 0 {
			removed[st.ID] = true
		}
	}
	for id := range removed {
		closeConn(id, stale[id])
		unregisterServerTools(reg, id, prevStatuses)
		if reg != nil && m.active(gen) {
			ns := "mcp_" + sanitizeName(id)
			for _, p := range reg.PendingNamespaces() {
				if p.Namespace.Name == ns {
					reg.ResolvePending(p, errors.New("MCP 服务器已从配置移除或禁用"))
				}
			}
		}
	}

	for _, cfg := range cfgs {
		if !m.active(gen) {
			return
		}
		st := ServerStatus{ID: cfg.ID, URL: cfg.URL, Enabled: cfg.Enabled, Tools: []ToolStatus{}}
		if !cfg.Enabled {
			m.appendStatusIfActive(gen, st)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, connectTimeout)
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "tree", Version: version.Version}, nil)
		hc := &http.Client{Transport: &headerRoundTripper{base: http.DefaultTransport, headers: cfg.Headers}}
		transport := &sdkmcp.StreamableClientTransport{
			Endpoint:             cfg.URL,
			HTTPClient:           hc,
			DisableStandaloneSSE: true,
		}
		session, err := client.Connect(cctx, transport, nil)
		if err != nil {
			slog.Warn("MCP 连接失败", "server", cfg.ID, "err", logging.ErrText(err, errTruncateLen))
			st.Error = logging.HeadRunes(err.Error(), errTruncateLen)
			cancel()
			resolve(cfg, errors.New(st.Error))
			m.appendStatusIfActive(gen, st)
			continue
		}
		remoteTools, lerr := listAllTools(cctx, session)
		cancel()
		if lerr != nil {
			slog.Warn("MCP 拉工具列表失败", "server", cfg.ID, "err", logging.ErrText(lerr, errTruncateLen))
			st.Error = logging.HeadRunes(lerr.Error(), errTruncateLen)
			_ = session.Close()
			resolve(cfg, errors.New(st.Error))
			m.appendStatusIfActive(gen, st)
			continue
		}
		conn := newServerConn(cfg, session)
		st.Connected = true
		ns := namespaceOf(cfg, session)
		// 注册工具前先预检代次，避免已关闭时仍把指向待关闭 session 的 Handler 写进注册表。
		if !m.active(gen) {
			closeConn(cfg.ID, conn)
			return
		}
		registered := m.registerTools(cfg, conn, remoteTools, reg, ns)
		st.Tools = registered
		old, ok := m.installConn(gen, cfg, conn, st)
		if !ok {
			// 安装前复核发现已关闭或代次过期：注销刚注册的工具并立即关闭连接。
			unregisterServerTools(reg, cfg.ID, []ServerStatus{st})
			closeConn(cfg.ID, conn)
			return
		}
		if old != nil {
			closeConn(cfg.ID, old)
		}
		resolve(cfg, nil)
		slog.Info("MCP 服务器已连接", "server", cfg.ID, "tools", len(registered))
	}
}

// appendStatus 追加一条状态并保持插入序（配置已按 ID 排序）。
func (m *Manager) appendStatus(st ServerStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendStatusLocked(st)
}

// appendStatusIfActive 仅在启动代次仍有效时追加状态，避免 Close 后复活。
func (m *Manager) appendStatusIfActive(gen uint64, st ServerStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.gen != gen {
		return
	}
	m.appendStatusLocked(st)
}

func (m *Manager) appendStatusLocked(st ServerStatus) {
	m.statuses = append(m.statuses, st)
}

// unregisterServerTools 注销指定服务器此前注册的外部工具。
func unregisterServerTools(reg *tools.Registry, id string, prev []ServerStatus) {
	if reg == nil {
		return
	}
	ns := "mcp_" + sanitizeName(id)
	for _, st := range prev {
		if st.ID != id {
			continue
		}
		for _, t := range st.Tools {
			reg.UnregisterHandler(t.RegisteredName, ns)
		}
	}
}

// registerTools 把远程工具逐个注册进注册表，返回已注册的展示列表。
// 同名内置工具（无 Handler）不覆盖；同名 MCP 工具原子替换为新连接 Handler。
func (m *Manager) registerTools(cfg ServerConfig, conn *serverConn, remote []*sdkmcp.Tool, reg *tools.Registry, ns tools.ToolNamespace) []ToolStatus {
	out := []ToolStatus{}
	for _, t := range remote {
		regName := registeredName(cfg.ID, t.Name)
		readOnly := m.isReadOnlyTool(cfg.ID, t)
		params := toolParameters(cfg, t)
		desc := fmt.Sprintf("[MCP %s/%s] %s", cfg.ID, t.Name, t.Description)
		remoteName := t.Name
		handler := func(ctx context.Context, argsJSON string) (tools.Result, error) {
			return conn.callTool(ctx, remoteName, argsJSON)
		}
		if reg != nil {
			// MCP 工具默认 deferred：不进 provider 声明，脚本经 BM25 发现并按名调用。
			def := tools.ToolDef{
				Name:        regName,
				Description: desc,
				ReadOnly:    readOnly,
				Parameters:  params,
				Handler:     handler,
				Exposure:    tools.ExposureDeferred,
				Namespace:   &ns,
			}
			if !reg.RegisterOrReplaceHandler(def) {
				slog.Warn("MCP 工具名冲突跳过", "server", cfg.ID, "remote", t.Name, "registered", regName)
				continue
			}
		}
		out = append(out, ToolStatus{
			RegisteredName: regName,
			RemoteName:     t.Name,
			Description:    t.Description,
			ReadOnly:       readOnly,
		})
	}
	return out
}

// callTool 在服务器串行槽下发起单次远程调用（90s 超时），等槽期间响应 ctx，把结果拼成文本。
func (c *serverConn) callTool(ctx context.Context, remoteName, argsJSON string) (tools.Result, error) {
	args, perr := tools.ParseArgsMap(argsJSON)
	if perr != nil {
		return tools.Result{IsErr: true}, fmt.Errorf("MCP 工具 %s 参数非 JSON: %w", remoteName, perr)
	}
	if args == nil {
		args = map[string]any{}
	}
	if !c.acquire(ctx) {
		return tools.Result{IsErr: true}, fmt.Errorf("MCP 工具 %s 等待前序调用时被取消: %w", remoteName, ctx.Err())
	}
	defer c.release()
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := c.session.CallTool(cctx, &sdkmcp.CallToolParams{Name: remoteName, Arguments: args})
	if err != nil {
		return tools.Result{IsErr: true}, fmt.Errorf("MCP 工具 %s 调用失败: %w", remoteName, err)
	}
	out := resultText(res)
	return tools.Result{Output: out, IsErr: res.IsError}, nil
}

// resultText 把 CallToolResult 的 Content 拼成文本：TextContent 取 Text，
// 结构化内容兜底 Marshal；Content 为空且有 StructuredContent 时用后者。
func resultText(res *sdkmcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *sdkmcp.TextContent:
			parts = append(parts, v.Text)
		default:
			if b, err := json.Marshal(c); err == nil {
				parts = append(parts, string(b))
			}
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n")
}

// listAllTools 分页拉全部远程工具（Cursor 逐页至 NextCursor 为空）。
func listAllTools(ctx context.Context, session *sdkmcp.ClientSession) ([]*sdkmcp.Tool, error) {
	var out []*sdkmcp.Tool
	cursor := ""
	for {
		res, err := session.ListTools(ctx, &sdkmcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		out = append(out, res.Tools...)
		if res.NextCursor == "" {
			return out, nil
		}
		cursor = res.NextCursor
	}
}

// isReadOnlyTool 判定远程工具是否只读：
// Annotations 存在时用其 ReadOnlyHint；否则仅当工具名在启动层注入的该服务器
// 只读兜底名单内时判只读，其余一律按写处理（保守，宁可串行也不误放行）。
func (m *Manager) isReadOnlyTool(serverID string, t *sdkmcp.Tool) bool {
	if t.Annotations != nil {
		return t.Annotations.ReadOnlyHint
	}
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.readOnlyTools == nil {
		return false
	}
	return m.readOnlyTools[serverID][t.Name]
}

// toolParameters 把远程 InputSchema 归一为注册表 Parameters：
// map[string]any 直接用；非 map（如 json.RawMessage 解出的其它形态）
// 包一层 {type:object} 兜底并 warn。
func toolParameters(cfg ServerConfig, t *sdkmcp.Tool) map[string]any {
	if m, ok := t.InputSchema.(map[string]any); ok && m != nil {
		return m
	}
	slog.Warn("MCP 工具 InputSchema 非 map 已兜底", "server", cfg.ID, "tool", t.Name)
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

// registeredName 生成注册名 mcp_<server>_<tool>，非法字符转 _。
func registeredName(serverID, toolName string) string {
	return "mcp_" + sanitizeName(serverID) + "_" + sanitizeName(toolName)
}

func sanitizeName(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}
		return '_'
	}, s)
}

// Close 关闭全部已连接连接并清表与状态快照；递增代次使进行中的 Start 安装失效。重复调用安全。
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.gen++
	conns := m.conns
	m.conns = map[string]*serverConn{}
	m.statuses = nil
	m.mu.Unlock()
	for id, c := range conns {
		closeConn(id, c)
	}
}

// closeConn 关闭单条连接；在锁外调用，避免 session.Close 的 DELETE 阻塞其它读写。
func closeConn(id string, c *serverConn) {
	if c == nil || c.session == nil {
		return
	}
	if err := c.session.Close(); err != nil {
		// SDK 对 Streamable HTTP 在 Close 时发 DELETE 终止会话，只等 5s；
		// 服务端不回应该 DELETE 即 deadline exceeded。该请求本就是
		// best-effort：本地连接随后仍被取消，远端会话自行空闲过期，
		// 故超时降为 Info，其余真实关闭失败仍 Warn。session.Close
		// 幂等且底层 closeOnce 缓存结果，重试 Close 不会重发 DELETE。
		if errors.Is(err, context.DeadlineExceeded) {
			slog.Info("MCP 连接关闭失败", "server", id, "err", logging.ErrText(err, 200))
		} else {
			slog.Warn("MCP 连接关闭失败", "server", id, "err", logging.ErrText(err, 200))
		}
	}
}

// headerRoundTripper 把配置 headers 注入每次出站请求（值永不打印、永不进日志）。
type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(h.headers) > 0 {
		r2 := req.Clone(req.Context())
		for k, v := range h.headers {
			r2.Header.Set(k, v)
		}
		req = r2
	}
	base := h.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}
