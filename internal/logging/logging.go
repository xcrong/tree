// Package logging 落盘日志：~/.local/share/tree/log/tree-YYYYMMDD-HHMMSS.log（0600，JSON Lines），
// current.log 软链恒指向本次文件；stderr 继续文本格式，方便前台肉眼看。
// 级别走 TREE_LOG_LEVEL（debug|info|warn|error，默认 info，非法值回落 info）。
// 每条记录统一带 event（稳定英文事件名，见 EventFor）：调用方未显式传 event 时由 handler
// 按 msg 映射派生，agent 可精确 grep '"event":"tool_failed"'，不依赖中文文案。
// 关联字段 thread/task 经 WithThread 注入 ctx，provider 层用 *Context 日志即自动携带。
// Key 永不落日志：调用方只传 Redacted/长度/状态码/截断 body，禁止传密钥明文。
package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/textutil"
)

var (
	setupOnce sync.Once
	logPath   string
	rotFile   *rotateWriter
)

// rotateMaxBytes 单文件大小上限：超过即轮转（tree-….log → tree-….log.1 … 最多保留 5 代）。
const rotateMaxBytes int64 = 10 << 20

// rotateKeep 代数：当前 + .1….4。
const rotateKeep = 5

// Setup 建目录（0700）+建文件（0600），把 slog 与标准 log 同时 tee 到文件（JSON）与 stderr（文本）。
// 幂等，主线程启动时调一次即可；测试里不调也能用（走 slog 默认 stderr）。
func Setup() string {
	setupOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		dir := filepath.Join(home, ".local", "share", "tree", "log")
		if mkerr := os.MkdirAll(dir, 0o700); mkerr != nil {
			fmt.Fprintf(os.Stderr, "tree logging: 创建日志目录 %s 失败: %v\n", dir, mkerr)
			return
		}
		// 旧日志清理：每次启动删 7 天前的 tree-*.log，防无限堆积；大小轮转让单文件也有界。
		pruneOldLogs(dir, 7*24*time.Hour)
		name := "tree-" + time.Now().Format("20060102-150405") + ".log"
		p := filepath.Join(dir, name)
		rw, rerr := newRotateWriter(p, rotateMaxBytes, rotateKeep)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "tree logging: 创建日志文件 %s 失败: %v\n", p, rerr)
			return
		}
		rotFile = rw
		linkCurrent(dir, name)
		level := parseLevel(os.Getenv("TREE_LOG_LEVEL"))
		fileHandler := &decorateHandler{inner: slog.NewJSONHandler(rw, &slog.HandlerOptions{Level: level})}
		consoleHandler := &decorateHandler{inner: slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})}
		slog.SetDefault(slog.New(&fanoutHandler{handlers: []slog.Handler{fileHandler, consoleHandler}}))
		// 标准 log 改道走 slog：直写文件会污染 JSONL（log.Fatal 等少数路径）。
		log.SetOutput(stdLogWriter{})
		logPath = p
	})
	return logPath
}

// stdLogWriter io.Writer：标准 log 包输出 → slog（event=std_log），保持文件恒为合法 JSONL。
type stdLogWriter struct{}

func (stdLogWriter) Write(p []byte) (int, error) {
	slog.Info(strings.TrimSpace(string(p)), "event", "std_log")
	return len(p), nil
}

// linkCurrent 建/刷新 current.log → 本次日志文件的相对软链（失败静默，不挡启动）。
// Windows 无软链权限时跳过。
func linkCurrent(dir, name string) {
	link := filepath.Join(dir, "current.log")
	_ = os.Remove(link)
	_ = os.Symlink(name, link)
}

// parseLevel 解析 TREE_LOG_LEVEL：非法值回落 INFO（不报错，避免环境变量写错拖垮启动）。
func parseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// pruneOldLogs 删 dir 下超过 maxAge 的 tree-*.log（含轮转代），current.log 不删；失败静默不挡启动。
func pruneOldLogs(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || e.Name() == "current.log" || len(e.Name()) < 5 || e.Name()[:5] != "tree-" || !isLogName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// isLogName 只放行 .log 与 .log.N（N 为正整数）轮转文件，避免 pruneOldLogs 误删普通文件/软链。
func isLogName(name string) bool {
	if strings.HasSuffix(name, ".log") {
		return len(name) > len(".log")
	}
	base, gen, ok := strings.Cut(name, ".log.")
	if !ok || base == "" || gen == "" {
		return false
	}
	for i := 0; i < len(gen); i++ {
		if gen[i] < '0' || gen[i] > '9' {
			return false
		}
	}
	return true
}

// ---- ctx 关联字段（thread/task） ----

type ctxKey struct{}

// WithThread 给 ctx 盖 thread/task 关联字段：该 ctx 下的 *Context 日志自动携带（记录里已有同名则不覆盖）。
func WithThread(ctx context.Context, threadID, taskID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if threadID == "" && taskID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, [2]string{threadID, taskID})
}

// ThreadFromCtx 取 WithThread 存的关联字段（无则空串）。
func ThreadFromCtx(ctx context.Context) (string, string) {
	if ctx == nil {
		return "", ""
	}
	v, ok := ctx.Value(ctxKey{}).([2]string)
	if !ok {
		return "", ""
	}
	return v[0], v[1]
}

// ---- event 派生 ----

// eventByMsg msg→稳定英文事件名。未命中走 fallbackEvent（清洗成 snake 只做兜底，
// 新高频事件应补这里的映射，而不是在调用点拼中文）。
var eventByMsg = map[string]string{
	// 启动/生命周期
	"tree 启动":       "app_started",
	"tree serve 就绪": "serve_ready",
	"服务异常退出":        "serve_failed",
	"收到退出信号，同步 Thread 后关闭":   "shutdown_signal",
	"关闭服务，同步 Thread":         "shutdown_sync",
	"在线更新完成，交接重启":            "update_restarting",
	"重启定位二进制失败":              "restart_locate_failed",
	"交接重启自检失败，保持当前进程存活":      "restart_preflight_failed",
	"交接重启拉起新实例失败，保持当前进程存活":   "restart_failed",
	"重启收尾完成":                 "restart_prepare_done",
	"重启收尾超时，仍有Thread未退出直接重启": "restart_prepare_timeout",
	"重启收尾同步Thread失败":         "restart_prepare_sync_failed",
	"重启收尾落盘失败，仍继续重启":         "restart_prepare_failed",
	"重启已中止，恢复被收尾中断的Thread":   "restart_aborted",
	"runLoop 重启收尾中断":         "run_restart_interrupted",
	"恢复续跑：补悬空工具结果":           "resume_repair_dangling_tools",
	"恢复续跑：文本尾推定完成":           "resume_completed_text_tail",
	"恢复续跑：已启动被打断Thread":      "resume_started",
	"自动开浏览器失败，请手动打开":         "open_browser_failed",
	// 供应商
	"供应商列表":           "providers_listed",
	"供应商":             "provider_info",
	"选择供应商":           "provider_selected",
	"供应商已切换":          "provider_switched",
	"供应商已更新并切换":       "provider_updated",
	"供应商已创建":          "provider_created",
	"供应商已更新":          "provider_updated_only",
	"供应商已删除":          "provider_deleted",
	"默认绑定已更新":         "defaults_updated",
	"供应商使用明文 api_key": "provider_plain_api_key",
	"旧键 providers.*.default_model 已废弃忽略，模型以 [defaults].model 或档案首项为准": "config_deprecated_key",
	"defaults.model 不在供应商模型档案中已忽略，回落档案首项":                             "config_default_model_ignored",
	"拉模型列表失败回配置": "provider_models_fallback",
	// Branch/Thread 恢复与落盘
	"Branch已恢复":                          "branches_loaded",
	"Thread已恢复":                          "threads_loaded",
	"Thread 恢复失败，从空启动":                   "threads_load_failed",
	"临时目录准备失败，跳过默认 tmp Branch":           "tmp_workspace_failed",
	"默认 tmp Branch 创建失败，跳过":              "tmp_branch_failed",
	"Thread同步失败":                         "thread_sync_failed",
	"Branch同步失败":                         "branch_sync_failed",
	"Thread落盘失败":                         "thread_save_failed",
	"SubThread落盘失败":                      "subthread_save_failed",
	"Branch落盘失败":                         "branch_save_failed",
	"Branch恢复失败":                         "branch_load_failed",
	"原子写失败":                              "atomic_write_failed",
	"Thread删盘失败":                         "thread_delete_failed",
	"SubThread删盘失败":                      "subthread_delete_failed",
	"Branch删盘失败":                         "branch_delete_failed",
	"Branch快照读失败已跳过":                     "branch_snapshot_read_failed_skipped",
	"Branch 文件损坏已跳过":                     "branch_file_corrupt_skipped",
	"Branch 文件名与头 ID 不符已跳过":              "branch_id_file_mismatch_skipped",
	"Thread 消息行损坏已跳过":                    "thread_rows_corrupt_skipped",
	"Thread 元数据读失败，整目录跳过":                "thread_meta_read_failed_skipped",
	"Thread 消息流读失败，整目录跳过":                "thread_msgs_read_failed_skipped",
	"Thread 目录名与元数据 ID 不符，整目录跳过":         "thread_dir_id_mismatch_skipped",
	"Thread 元数据损坏，整目录跳过":                 "thread_meta_corrupt_skipped",
	"Thread ID 非法，整目录跳过":                 "thread_invalid_id_skipped",
	"Branch ID 非法已跳过":                    "branch_invalid_id_skipped",
	"Thread Children 指向缺失 SubThread 已剪枝": "thread_children_pruned",
	"Branch ThreadIDs 指向缺失 Thread 已剪枝":   "branch_thread_ids_pruned",
	// turn 生命周期
	"prompt 已受理":             "prompt_accepted",
	"prompt 拒绝：Thread串行中":    "prompt_rejected_busy",
	"prompt 拒绝：已归档":          "prompt_rejected_archived",
	"prompt 拒绝：SubThread已归档": "prompt_rejected_sub_archived",
	"prompt 拒绝：SubThread串行中": "prompt_rejected_sub_busy",
	"prompt 拒绝：Thread不存在":    "prompt_rejected_not_found",
	"runLoop 开始":             "run_started",
	"runLoop 迭代":             "run_iter",
	"runLoop Thread成功":       "run_succeeded",
	"runLoop Thread失败":       "run_failed",
	"runLoop Thread取消":       "run_cancelled",
	"runLoop 无 provider":     "run_no_provider",
	"runLoop Thread消失":       "run_thread_gone",
	"runLoop 迭代前已取消":         "run_cancelled_before_iter",
	"runLoop 压缩后已取消":         "run_cancelled_after_compact",
	"runLoop 二判后已取消":         "run_cancelled_after_judge",
	"runLoop provider 取消":    "provider_cancelled",
	"runLoop provider 失败":    "provider_failed",
	"runLoop provider 不可重试":  "provider_nonretryable",
	"runLoop provider 重试耗尽":  "provider_retries_exhausted",
	"runLoop provider 重试":    "provider_retry",
	"runLoop 重试等待超上限":        "provider_retry_wait_exceeds_max_delay",
	"runLoop 退避中取消":          "provider_backoff_cancelled",
	"runLoop context 穿透强制压缩": "compact_forced_context_overflow",
	"runLoop 强制压缩失败":         "compact_forced_failed",
	"runLoop 发现新消息继续消费":      "run_consumed_new_messages",
	"runLoop 冒号偷懒续跑":         "run_lazy_colon_continue",
	"runLoop LLM判定续跑":        "run_llm_judge_continue",
	"runLoop 文本回捞工具调用":       "run_recovered_toolcalls",
	// LLM 二判
	"LLM二判结果":      "judge_result",
	"LLM二判失败按完工放行": "judge_failed_fallback_done",
	// 自动思考强度
	"思考强度自动判定": "auto_thinking_effort_decided",
	"思考强度判官工种绑定解析失败回退本 turn 模型": "auto_thinking_effort_judge_fallback",
	// 工具
	"tool 执行":                              "tool_executed",
	"tool 执行失败":                            "tool_failed",
	"tool thread not found":                "tool_thread_not_found",
	"explorer tried non-readonly MCP tool": "explorer_mcp_blocked",
	// provider 三协议
	"responses 请求":           "provider_request",
	"chat 请求":                "provider_request",
	"anthropic 请求":           "provider_request",
	"responses 成功":           "provider_succeeded",
	"chat 成功":                "provider_succeeded",
	"anthropic 成功":           "provider_succeeded",
	"responses 编码请求失败":       "provider_encode_failed",
	"chat 编码请求失败":            "provider_encode_failed",
	"anthropic 编码请求失败":       "provider_encode_failed",
	"responses 首字节失败":        "provider_first_byte_failed",
	"chat 首字节失败":             "provider_first_byte_failed",
	"anthropic 首字节失败":        "provider_first_byte_failed",
	"responses 空消息":          "provider_empty_message",
	"responses 缺 call_id 跳过": "provider_missing_call_id",
	"provider 首字节 200":       "provider_first_byte_ok",
	"provider 建请求失败":         "provider_build_failed",
	"provider 请求取消":          "provider_request_cancelled",
	"provider 请求异常":          "provider_request_error",
	"provider 非 200":         "provider_non200",
	// compact
	"compact 已压缩":          "compact_done",
	"手动 compact 已快照硬切":     "compact_snapshot_done",
	"auto-compact 触发":      "compact_auto_triggered",
	"auto-compact 跳过":      "compact_auto_skipped",
	"compact 拒绝：Thread串行中": "compact_rejected_busy",
	"压缩重写落盘失败":             "compact_rewrite_save_failed",
	// steer / 斜杠 / 附件
	"steer 已受理":          "steer_accepted",
	"steer 已插入（空挡消费）":    "steer_inserted_idle",
	"steer 拒绝：Thread不存在": "steer_rejected_not_found",
	"斜杠命令已展开":            "slash_expanded",
	"buildReq 跳过缺失附件":    "attachment_missing_skipped",
	// 删除/归档拒绝
	"delete 拒绝：Thread串行中":    "delete_rejected_busy",
	"delete 拒绝：SubThread串行中": "delete_rejected_sub_busy",
	"delete 拒绝：子树串行中":        "delete_rejected_subtree_busy",
	"删 Branch拒绝：Thread串行中":   "branch_delete_rejected_busy",
	"删 Branch拒绝：子树已变更":       "branch_delete_rejected_changed",
	"删 Branch拒绝：子树串行中":       "branch_delete_rejected_subtree_busy",
	// 标题精修
	"LLM 起名失败回退截断": "title_llm_failed_fallback",
	// spawn / wake（键必须是现行 slog 文案：调用点在 engine/queue.go 的 enqueueWake 系列，
	// 旧 "wakeParent …" 文案已不存在，留着就是永远命中不了的死键）
	"spawn 已启动 SubThread":        "subthread_spawned",
	"enqueueWake 已唤醒 Thread":     "parent_woken",
	"enqueueWake 已入队":            "parent_wake_queued",
	"enqueueWake 已入队（不启 turn）":   "parent_wake_queued_no_turn",
	"唤醒队列已清空：父已归档":               "wake_queue_cleared_archived",
	"恢复续跑：已启动排队唤醒Thread":         "resume_started_queued_wake",
	"enqueueWake 丢弃：Thread 不存在":  "parent_wake_dropped_parent_gone",
	"enqueueWake 丢弃：Thread 已归档":  "parent_wake_dropped_parent_archived",
	"enqueueWake 丢弃：Thread 工种为空": "parent_wake_dropped_no_kind",
	// provider 绑定回落
	"Thread 绑定供应商解析失败":                 "thread_provider_unresolvable",
	"SubThread 工种供应商解析失败回落父 Thread 模型": "subthread_provider_fallback",
	// MCP
	"MCP 配置路径获取失败，跳过 MCP":          "mcp_config_path_failed",
	"MCP 配置加载失败，跳过 MCP":            "mcp_config_load_failed",
	"MCP 服务器 ID 非法跳过":              "mcp_server_invalid_id",
	"MCP 服务器 URL 非法跳过":             "mcp_server_invalid_url",
	"MCP 连接失败":                     "mcp_connect_failed",
	"MCP 拉工具列表失败":                  "mcp_list_tools_failed",
	"MCP 服务器已连接":                   "mcp_connected",
	"MCP 工具名冲突跳过":                  "mcp_tool_conflict_skipped",
	"MCP 工具 InputSchema 非 map 已兜底": "mcp_tool_schema_fallback",
	"MCP 连接关闭失败":                   "mcp_connection_close_failed",
	// prompt 注入（文件读失败跳过）
	"读 AGENTS.md 失败，跳过注入":     "agents_md_read_failed",
	"读 skills 目录失败，跳过注入":      "skills_dir_read_failed",
	"读 SKILL.md 失败，跳过该 skill": "skill_read_failed",
	"读 commands 目录失败，跳过注入":    "commands_dir_read_failed",
	"读命令文件失败，跳过":              "command_file_read_failed",
	"读斜杠命令失败，跳过":              "slash_command_read_failed",
	// 启动降级 / 无鉴权外露 / 托盘：纯 CJK 文案不补映射就会 fallback 成 event="msg"
	"监听非本机地址且无鉴权": "serve_remote_no_auth",
	"无可用供应商：服务降级启动，请在设置页新建供应商（配置路径见上方启动日志）": "startup_degraded_no_provider",
	"默认供应商不存在，降级启动":           "startup_degraded_provider_missing",
	"启动供应商构建失败，降级启动（可进设置页修复）": "startup_degraded_provider_build_failed",
	"托盘事件循环退出":                "tray_loop_exited",
	// api / 事件总线 / 终端
	"api 失败":              "api_failed",
	"事件总线丢弃终端事件":          "event_bus_dropped_terminal",
	"退出同步 Thread 失败":      "shutdown_sync_failed",
	"终端 attach 失败":        "terminal_attach_failed",
	"终端连接结束":              "terminal_closed",
	"终端 WebSocket 握手失败":   "terminal_ws_handshake_failed",
	"终端写 PTY 失败":          "terminal_pty_write_failed",
	"终端退出帧写入失败":           "terminal_exit_frame_failed",
	"终端设置 PTY 尺寸失败":       "terminal_pty_resize_failed",
	"后台 git fetch 失败":     "git_fetch_background_failed",
	"chat SSE 帧解码失败":      "chat_sse_frame_decode_failed",
	"responses SSE 帧解码失败": "responses_sse_frame_decode_failed",
	"anthropic SSE 帧解码失败": "anthropic_sse_frame_decode_failed",
	"responses 失败":        "responses_failed",
}

// EventFor 返回 msg 的稳定事件名：精确映射优先，其次按"op 拒绝：原因"规则派生，
// 最后清洗 msg 成 snake_case 兜底（保证 event 字段永不为空）。
func EventFor(msg string) string {
	if ev, ok := eventByMsg[msg]; ok {
		return ev
	}
	// 显式拒绝拼接：op+" 拒绝："+label+reason（prepareTurnLocked 的 op 可为 prompt/steer），
	// 从消息前缀识别 op，避免 steer 拒绝被误标成 prompt 事件。
	if i := strings.Index(msg, " 拒绝："); i > 0 {
		if prefix, ok := rejectionOpPrefix(msg[:i]); ok {
			if reason, ok := rejectionReason(msg[i+len(" 拒绝："):]); ok {
				return prefix + "_rejected_" + reason
			}
		}
	}
	if strings.HasSuffix(msg, " SSE 解析失败") {
		return "provider_sse_parse_failed"
	}
	return fallbackEvent(msg)
}

// rejectionOpPrefix 只放行已知 op，其余文案保持原 fallback 行为，避免误造事件名。
func rejectionOpPrefix(op string) (string, bool) {
	switch op {
	case "prompt", "steer", "compact", "delete":
		return op, true
	}
	return "", false
}

// rejectionReason 从"拒绝："后的标签派生原因名；SubThread 前缀须先于 Thread/已归档判定。
func rejectionReason(rest string) (string, bool) {
	switch {
	case strings.HasSuffix(rest, "SubThread已归档"):
		return "sub_archived", true
	case strings.HasSuffix(rest, "已归档"):
		return "archived", true
	case strings.HasSuffix(rest, "未绑定工作区"):
		return "no_workspace", true
	case strings.HasSuffix(rest, "未知斜杠命令"):
		return "unknown_slash", true
	case strings.HasSuffix(rest, "块非法"), strings.HasSuffix(rest, "附件非法"):
		return "bad_block", true
	case strings.HasSuffix(rest, "SubThread串行中"):
		return "sub_busy", true
	case strings.HasSuffix(rest, "Thread串行中"):
		return "busy", true
	}
	return "", false
}

// fallbackEvent 清洗任意 msg 成 snake_case 兜底名（非字母数字转 _，连续合并，首尾去 _，上限 48 字）。
func fallbackEvent(msg string) string {
	var b strings.Builder
	lastUnderscore := true // 开头不产 _
	for _, r := range msg {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r - 'A' + 'a')
			lastUnderscore = false
		default:
			// CJK 等一律转 _：兜底名只保稳定可 grep，不承诺可读（中文在 msg 里）。
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	s := strings.Trim(b.String(), "_")
	if s == "" {
		return "msg"
	}
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "_")
	}
	return s
}

// ---- handler 装饰：event 注入 + ctx 关联 ----

type decorateHandler struct{ inner slog.Handler }

func (h *decorateHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *decorateHandler) Handle(ctx context.Context, r slog.Record) error {
	r = decorateRecord(ctx, r)
	return h.inner.Handle(ctx, r)
}

func (h *decorateHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &decorateHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h *decorateHandler) WithGroup(name string) slog.Handler {
	return &decorateHandler{inner: h.inner.WithGroup(name)}
}

// decorateRecord 补 event（记录里无显式 event 才派生）与 ctx 的 thread/task（记录里无同名才补）。
func decorateRecord(ctx context.Context, r slog.Record) slog.Record {
	hasEvent, hasThread, hasTask := false, false, false
	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "event":
			hasEvent = true
		case "thread":
			hasThread = true
		case "task":
			hasTask = true
		}
		return true
	})
	out := r.Clone()
	if !hasEvent {
		out.AddAttrs(slog.String("event", EventFor(r.Message)))
	}
	if threadID, taskID := ThreadFromCtx(ctx); threadID != "" || taskID != "" {
		if threadID != "" && !hasThread {
			out.AddAttrs(slog.String("thread", threadID))
		}
		if taskID != "" && !hasTask {
			out.AddAttrs(slog.String("task", taskID))
		}
	}
	return out
}

// fanoutHandler 把同一记录分发到文件（JSON）与 stderr（文本）两个 handler。
type fanoutHandler struct{ handlers []slog.Handler }

func (h *fanoutHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, hh := range h.handlers {
		if hh.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h *fanoutHandler) Handle(ctx context.Context, r slog.Record) error {
	var firstErr error
	for _, hh := range h.handlers {
		if !hh.Enabled(ctx, r.Level) {
			continue
		}
		if err := hh.Handle(ctx, r); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := &fanoutHandler{handlers: make([]slog.Handler, len(h.handlers))}
	for i, hh := range h.handlers {
		out.handlers[i] = hh.WithAttrs(attrs)
	}
	return out
}

func (h *fanoutHandler) WithGroup(name string) slog.Handler {
	out := &fanoutHandler{handlers: make([]slog.Handler, len(h.handlers))}
	for i, hh := range h.handlers {
		out.handlers[i] = hh.WithGroup(name)
	}
	return out
}

// ---- 按大小轮转 ----

type rotateWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	file     *os.File
	size     int64
}

// NewRotatingWriter 打开按大小轮转的追加日志（0600，上限 rotateMaxBytes，保留 rotateKeep 代），
// 供非 slog 的裸文本日志（如 ta.log）复用现成 rotateWriter，不另造框架；调用方负责 Close。
func NewRotatingWriter(path string) (io.WriteCloser, error) {
	return newRotateWriter(path, rotateMaxBytes, rotateKeep)
}

func newRotateWriter(path string, maxBytes int64, keep int) (*rotateWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	var size int64
	if err == nil {
		size = st.Size()
	}
	return &rotateWriter{path: path, maxBytes: maxBytes, keep: keep, file: f, size: size}, nil
}

// Close 关闭当前日志文件（幂等）。
func (w *rotateWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	return w.file.Close()
}

func (w *rotateWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.file.Write(p)
	w.size += int64(n)
	if err == nil && w.maxBytes > 0 && w.size >= w.maxBytes {
		w.rotateLocked()
	}
	return n, err
}

// rotateLocked 轮转：tree-….log → .log.1 → … → .log.(keep-1)，最老的删掉；新代上限即当前文件。
// 任何一步失败都不把 w.file 置 nil，并把错误直写 stderr（持 w.mu 时不能经 slog 写回）。
func (w *rotateWriter) rotateLocked() {
	old := w.file
	if old == nil {
		return
	}
	var err error
	if closeErr := old.Close(); closeErr != nil {
		err = fmt.Errorf("关闭当前日志: %w", closeErr)
	} else if w.keep < 2 {
		err = fmt.Errorf("keep=%d 无法轮转", w.keep)
	} else {
		for i := w.keep - 2; i >= 1; i-- {
			if e := os.Rename(fmt.Sprintf("%s.%d", w.path, i), fmt.Sprintf("%s.%d", w.path, i+1)); e != nil && !os.IsNotExist(e) {
				err = errors.Join(err, fmt.Errorf("轮转第 %d 代: %w", i, e))
			}
		}
		if e := os.Remove(fmt.Sprintf("%s.%d", w.path, w.keep-1)); e != nil && !os.IsNotExist(e) {
			err = errors.Join(err, fmt.Errorf("删除最老一代: %w", e))
		}
		if e := os.Rename(w.path, w.path+".1"); e != nil {
			err = errors.Join(err, fmt.Errorf("归档当前日志: %w", e))
			// 归档失败：不截断原文件，追加模式重开继续写，避免已写内容丢失。
			if f, oe := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); oe == nil {
				// size 归零，避免文件已超阈值时每次 Write 都重试轮转、刷屏 stderr。
				w.file, w.size = f, 0
				w.reportRotateError(err)
				return
			} else {
				err = errors.Join(err, fmt.Errorf("追加重开当前日志: %w", oe))
			}
		} else if f, oe := os.OpenFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); oe == nil {
			w.file, w.size = f, 0
			if err != nil {
				w.reportRotateError(err)
			}
			return
		} else {
			err = errors.Join(err, fmt.Errorf("新建当前日志: %w", oe))
			// 截断重开失败：回退追加模式再开一次，保证后续日志不丢口。
			if f, ae := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); ae == nil {
				w.file, w.size = f, 0
				w.reportRotateError(err)
				return
			} else {
				err = errors.Join(err, fmt.Errorf("追加重开当前日志: %w", ae))
			}
		}
	}
	// 重开全部失败：保留非 nil 的旧句柄（已关闭时 Write 返回明确错误，不会 nil panic）。
	w.file = old
	w.reportRotateError(err)
}

// reportRotateError 直写 stderr：rotateLocked 持有 w.mu，不能再经 slog/log 写回 rotateWriter。
func (w *rotateWriter) reportRotateError(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "tree logging: 轮转 %s 失败: %v\n", w.path, err)
	}
}

// Trunc 按 rune 截断到 n 字：头+尾各保留一半，中间标省略数（错误尾部常含根因，只留头会丢）。
func Trunc(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	head := n / 2
	tail := n - head
	return fmt.Sprintf("%s…[%d chars omitted]…%s", textutil.HeadRunes(s, head), len(r)-n, textutil.TailRunes(s, tail))
}

// HeadRunes 取前 n 个 rune（无后缀）；n<=0 回空串（真源 internal/textutil.HeadRunes）。
func HeadRunes(s string, n int) string {
	return textutil.HeadRunes(s, n)
}

// ErrText 把 err 转成头尾截断后的单行文本，透传进日志/UI 时用。
func ErrText(err error, n int) string {
	if err == nil {
		return ""
	}
	return Trunc(err.Error(), n)
}
