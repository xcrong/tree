package engine

import (
	"encoding/base64"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"log/slog"
	"strings"
)

func (e *Engine) buildReq(threadID string) *providers.ChatReq {
	req, err := e.buildReqErr(threadID)
	if err != nil {
		slog.Warn("buildReq 失败", "thread", threadID, "err", logging.ErrText(err, 300))
		return nil
	}
	return req
}

// buildReqErr 把Thread历史转统一请求；带版本化归档的压缩块在此按视觉能力展开，
// 展示流不改、近期尾部原样保留；归档产物缺失/损坏/版本不符显式回 error。
func (e *Engine) buildReqErr(threadID string) (*providers.ChatReq, error) {
	return e.buildReqErrWithEffort(threadID, "")
}

// buildReqErrWithEffort 在 buildReqErr 之上按 per-turn 覆盖思考强度（空=不覆盖）：
// 覆盖只作用于返回的 ChatReq，不改 Thread/SubThread 落盘字段（底栏用户选择不动）。
func (e *Engine) buildReqErrWithEffort(threadID, effortOverride string) (*providers.ChatReq, error) {
	req, _, err := e.buildReqCore(threadID, effortOverride, false)
	return req, err
}

// buildBtwReq 取 /btw 侧问请求：与 buildReqErrWithEffort 同源（同绑定/同 system 提示/同窗口历史），
// 但只下发只读工具白名单（绝不下发 spawn/codemode/写工具），一并回解析出的 provider 供侧问调用。
func (e *Engine) buildBtwReq(threadID string) (*providers.ChatReq, providers.Provider, error) {
	return e.buildReqCore(threadID, "", true)
}

// buildReqCore 是 buildReqErrWithEffort 与 buildBtwReq 的共用骨架；btwOnly=true 时裁成只读工具子集。
// Thread 不存在回 (nil, nil, nil)。
func (e *Engine) buildReqCore(threadID, effortOverride string, btwOnly bool) (*providers.ChatReq, providers.Provider, error) {
	// 先锁内快照Thread（含绑定，并按需载入消息），锁外解析模型并转换（避免 resolver 在 e.mu 内阻塞）。
	e.mu.Lock()
	ensureOK := e.ensureMsgsLocked(threadID)
	var kind domain.ThreadKind
	var workspaces []domain.Workspace
	var msgs []domain.Message
	var providerID, model, thinkingEffort, parentThreadID string
	var storeDir string
	isThread := false
	exists := false
	if t, ok := e.threads[threadID]; ok {
		if !ensureOK {
			err := e.convUnreachableErrLocked(threadID)
			e.mu.Unlock()
			return nil, nil, err
		}
		exists = true
		isThread = true
		kind = t.Kind
		providerID, model = t.ProviderID, t.Model
		thinkingEffort = t.ThinkingEffort
		storeDir = e.storeDir
		workspaces = domain.CloneWorkspaces(t.Workspaces)
		msgs = append([]domain.Message(nil), t.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]domain.Block(nil), t.Messages[i].Blocks...)
		}
	} else if s, ok := e.subThreads[threadID]; ok {
		if !ensureOK {
			err := e.convUnreachableErrLocked(threadID)
			e.mu.Unlock()
			return nil, nil, err
		}
		exists = true
		isThread = false
		kind = s.Kind
		providerID, model = s.ProviderID, s.Model
		parentThreadID = s.ParentThreadID
		thinkingEffort = s.ThinkingEffort
		storeDir = e.storeDir
		workspaces = domain.CloneWorkspaces(s.Workspaces)
		msgs = append([]domain.Message(nil), s.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]domain.Block(nil), s.Messages[i].Blocks...)
		}
	}
	e.mu.Unlock()
	if !exists {
		return nil, nil, nil
	}
	// 展示历史不进模型：窗口取上一个压缩块记下的保留起点到流尾，
	// 窗口内的压缩块在拼请求时提到最前（摘要先于它所总结的历史）；展示流顺序不动。
	msgs = modelMsgs(msgs)
	if btwOnly {
		// 侧问与主 turn 并行：快照可能停在工具批次中途（function_call 已落盘、tool output 未回）。
		// 主 loop 发请求前靠 repairDanglingToolResults 落盘补齐，侧问绝不写真历史，
		// 改在快照副本尾部补占位 toolresult 闭合批次，防网关拒悬空 function_call。
		msgs = closeOpenToolBatchSnapshot(msgs)
	}
	// SubThread模型与 runLoop 的 prov 同源（工种默认/父兜底），不取快照 ProviderID/Model，
	// 否则工种默认被改后会出现新 provider 配旧模型名；resolveSubBinding 回落父Thread需 e.mu，
	// 只能在上面释放锁后调用，与 compact/context_usage 同范式。
	var prov providers.Provider
	var reqModel string
	if isThread {
		view := domain.Thread{ID: threadID, Kind: kind, ProviderID: providerID, Model: model, ThinkingEffort: thinkingEffort}
		prov, reqModel = e.resolveBinding(view)
	} else {
		prov, reqModel = e.resolveSubBinding(domain.SubThread{ID: threadID, Kind: kind, ParentThreadID: parentThreadID})
	}
	// 视觉能力口径与 providers.SupportsVision 一致：档案显式 vision=false 才关，
	// 未声明默认支持（不按模型名猜）；但本进程内已被 provider 明确拒图过的
	// provider+model 记入 visionDenied，此后一律走文本视图，不再每轮撞一次。
	vision := providers.SupportsVision(prov, reqModel) && !e.visionDeniedFor(prov, reqModel)
	// 连续压缩时窗口内可能有多个归档头块；最新归档的 Source 已累计此前全部归档，
	// 只展开时间序最后一个，避免前次归档重复出现并耗尽单次请求预算。
	lastArchiveHead := -1
	for i, m := range msgs {
		if isCompactOnly(m) && m.Blocks[0].Compact != nil && m.Blocks[0].Compact.ArchivePath != "" {
			lastArchiveHead = i
		}
	}
	archiveBudget := newArchiveReqBudget()
	var out []providers.Message
	toolImages := map[string][]string{}
	for i, m := range msgs {
		pm := providers.Message{Role: m.Role}
		// 有版本化归档的压缩块：在请求构造时展开为文本视图（或显式 vision 模型的图像帧），
		// 不修改展示流，之后的新消息仍原样接在尾部。
		if isCompactOnly(m) && m.Blocks[0].Compact != nil && m.Blocks[0].Compact.ArchivePath != "" {
			if i != lastArchiveHead {
				// 最新累计归档已经包含更早归档；旧 marker 不能再以提示文本重复进入请求。
				continue
			}
			expanded, err := e.expandArchiveBlocks(threadID, m.Blocks[0], vision, archiveBudget)
			if err != nil {
				return nil, nil, err
			}
			pm.Blocks = expanded
			out = append(out, pm)
			continue
		}
		for _, blk := range m.Blocks {
			// toolresult 图片附件引用（Name=attID, Args=mime）：vision 模型回读附件拼 data URL，
			// 放进 ChatReq.ToolImages 供三协议按各自形态下发；非 vision/附件缺失只留文本占位。
			if blk.Kind == "toolresult" && blk.Name != "" && !blk.IsErr && blk.ToolID != "" {
				attached := false
				if vision && storeDir != "" {
					if raw, mime, err := domain.OpenAttachment(storeDir, threadID, blk.Name); err == nil {
						toolImages[blk.ToolID] = append(toolImages[blk.ToolID], "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(raw))
						attached = true
					} else {
						slog.Warn("buildReq toolresult 附件缺失，降级文本占位", "thread", threadID, "att", blk.Name, "err", err)
					}
				}
				if !attached && strings.TrimSpace(blk.Text) == "" {
					blk.Text = "(see attached image)"
				}
			}
			if blk.Kind == "image" {
				if !vision {
					// 非视觉模型（含拒图降级后）：图片块降为文本占位，不把图发给纯文本模型打挂整轮。
					pm.Blocks = append(pm.Blocks, providers.Block{Kind: "text", Text: "(image omitted: this model does not support vision)"})
					continue
				}
				// image 块只存引用（Name=attID）：此处预读拼成 provider 可消费的 data URL，
				// 塞 Args（data:<mime>;base64,<b64>），Text 留空，Kind 保持 image，
				// 供下一轮三转换器直接用，不把盘路径漏进 provider。读不到则跳过该块。
				raw, mime, err := domain.OpenAttachment(storeDir, threadID, blk.Name)
				if err != nil {
					slog.Warn("buildReq 跳过缺失附件", "thread", threadID, "att", blk.Name)
					continue
				}
				pm.Blocks = append(pm.Blocks, providers.Block{
					Kind: "image",
					Name: blk.Name,
					Args: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw),
				})
				continue
			}
			// providers.Block 是 domain.Block 的别名，直接值拷（签名/加密字段随块原样透传）。
			pm.Blocks = append(pm.Blocks, blk)
		}
		if len(pm.Blocks) == 0 && len(m.Blocks) != 0 {
			continue
		}
		out = append(out, pm)
	}
	var tdefs []providers.ToolDef
	// 能力表统一决定谁能 spawn、谁只读；btw 侧问强制压成只读子集（侧问只读白名单独立，
	// 不适合塞进 per-kind 表：它是 /btw 通道属性，与工种无关）。
	cap := domain.Capability(isThread, kind)
	canSpawn := !btwOnly && cap.CanSpawn
	readOnlySub := cap.ReadOnly
	// Super Tree 工具面由能力表 allowlist 锁死：只下发名单内工具（含 ask_user），
	// 无任何执行工具；非 Super 永不下发专属工具（tree_*/memory_*/calendar_*）。
	isSuper := kind == domain.KindSuper
	opts := e.getCodemodeOptions()
	allDefs := e.registry.List()
	var listedDirect []tools.ToolDef
	for _, t := range allDefs {
		// [tools] disabled：被禁工具不下发、不进 <tools>、不进 codemode 内联声明。
		if e.isToolDisabled(t.Name) {
			continue
		}
		if !cap.AllowsTool(t.Name) {
			continue
		}
		if !isSuper && domain.IsSuperOnlyTool(t.Name) {
			continue
		}
		// btw 侧问只下发只读白名单（registry 里 ReadOnly 且非 spawn/codemode），写工具永不下发。
		// Super 的 btw 与 allowlist 取交集后为空名单（侧问只读不调度），天然禁用。
		if btwOnly {
			if t.ReadOnly && btwToolAllowed(t.Name) {
				tdefs = append(tdefs, providers.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
			}
			continue
		}
		// 暴露档位是工具声明的唯一决策点：deferred/codemode 不进 provider Tools 与 <tools>，
		// 但 registry.ExecuteHandler 执行路径不变，脚本仍可调用。
		if !t.Declared() {
			continue
		}
		if (t.Name == "spawn" || isSubControlTool(t.Name)) && !canSpawn {
			continue
		}
		// ask_user 只下发顶层 Thread：SubThread 的决策归口父 Thread（见 ask.go）。
		if t.Name == "ask_user" && !isThread {
			continue
		}
		if readOnlySub && t.Handler != nil && !t.ReadOnly {
			continue
		}
		// codemode-only 模式把 direct 工具收进 codemode 声明；Super 无 codemode，
		// 其调度工具恒直发（否则总管在该模式下无工具可用）。
		if !isSuper && opts.Mode == prompt.CodemodeModeOnly && t.Exposure != tools.ExposureModelOnly {
			listedDirect = append(listedDirect, t)
			continue
		}
		tdefs = append(tdefs, providers.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	// 首条 system：底座 preamble(Thread/SubThread 有别) → 本 turn 实发工具(按注册表顺序，不置顶) → dispatch(仅父 Thread worker) → rules → docs(TODO 空) → branch_context → skills → commands → cwd，
	// 合一条（anthropic 单抽 system 字段，多条合并口径不一）。
	names := make([]string, 0, len(tdefs))
	for _, t := range tdefs {
		names = append(names, t.Name)
	}
	// codemode 对 Thread/SubThread/explorer 一律下发，声明按注册表 schema 动态渲染防漂移；
	// 只读 SubThread 只声明只读可调工具（执行点 codDispatch 还会再拦一层，声明只是省无效往返）。
	var callable []tools.ToolDef
	for _, n := range codemodeCallable {
		if e.isToolDisabled(n) {
			continue
		}
		if def, ok := e.registry.Get(n); ok {
			if readOnlySub && !def.ReadOnly {
				continue
			}
			callable = append(callable, def)
		}
	}
	// spawn 声明口径与 direct 工具下发一致：只给顶层 worker Thread，且未被配置禁用；
	// 片段内受理走 codDispatch 的同源特判，SubThread 侧仍由 SpawnSubThread 拒绝。
	if canSpawn && !e.isToolDisabled("spawn") {
		if def, ok := e.registry.Get("spawn"); ok {
			callable = append(callable, def)
		}
	}
	// sub_* 声明口径同 spawn：只给能 spawn 的顶层 worker Thread，逐个尊重禁用配置；
	// 片段内受理走 codDispatch 的同源特判，父子权限由 runSubControlTool 权威校验。
	if canSpawn {
		for _, n := range []string{"sub_list", "sub_steer", "sub_interrupt", "sub_btw"} {
			if e.isToolDisabled(n) {
				continue
			}
			if def, ok := e.registry.Get(n); ok {
				callable = append(callable, def)
			}
		}
	}
	codemodeSection := ""
	for _, n := range names {
		if n == "codemode" && !btwOnly {
			var pending []*tools.PendingNamespace
			if e.registry != nil {
				pending = e.registry.PendingNamespaces()
			}
			codemodeSection = prompt.CodemodeSection(prompt.CodemodeSectionOpts{
				Callable:     callable,
				Namespaces:   e.enabledNamespaces(),
				Pending:      pending,
				Mode:         opts.Mode,
				InlineBudget: opts.InlineBudget,
				ListedDirect: listedDirect,
				ReadOnlyOnly: readOnlySub,
			})
			break
		}
	}
	dispatch := ""
	if canSpawn {
		dispatch = prompt.DispatchRules()
	}
	// Super 不给执行向文案：rules（路径/编辑/测试口径）、工作区 instructions/skills/
	// commands/cwd 全跳过（它无 Workspace，LoadCommands 的内置块也是执行面噪音），
	// 改注入记忆精简版。codemode section 已因名单无 codemode 自然为空，dispatch 同理。
	rules, instructions, skills, commands, cwd, memorySection := "", "", "", "", "", ""
	if isSuper {
		if !btwOnly {
			memorySection = e.superMemorySection()
		}
	} else {
		rules = prompt.Rules(names)
		instructions = prompt.LoadInstructions(workspaces)
		skills = prompt.LoadSkills(workspaces)
		commands = prompt.LoadCommands(workspaces)
		cwd = prompt.Cwd(workspaces)
	}
	if sys := prompt.Assemble(prompt.Preamble(isThread, kind), prompt.ToolsSection(names), codemodeSection, dispatch, rules, memorySection, instructions, skills, commands, cwd); sys != "" {
		out = append([]providers.Message{{
			Role:   "system",
			Blocks: []providers.Block{{Kind: "text", Text: sys}},
		}}, out...)
	}
	return &providers.ChatReq{Model: reqModel, Messages: out, Tools: tdefs, ThinkingEffort: firstNonEmpty(providers.NormalizeEffort(effortOverride), providers.NormalizeEffort(thinkingEffort)), ThreadID: threadID, SessionID: e.sessionID(threadID), ToolImages: toolImages}, prov, nil
}

// providerBlocksToThread 把 provider 消息块拷成落盘块（appendAssistant 共用口径）。
// providers.Block 是 domain.Block 的别名（同一份真源），只需拷切片不共享底层数组。
func providerBlocksToThread(blocks []providers.Block) []domain.Block {
	return append([]domain.Block(nil), blocks...)
}

// appendAssistant 落盘 assistant 即 bump 版本并保存（同一 e.mu 临界区，盘上 rev 不落后事件），
// 供 acceptAssistant 发 thread.assistant_appended；归档/Thread 不存在时 ok=false 且不改任何状态。
func (e *Engine) appendAssistant(threadID string, msg providers.Message) (domain.Message, int, uint64, uint64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存守卫与 appendMessageLocked 同口径（与 setStatus 同口径，只有归档方法能解封）。
	h, ok := e.convLocked(threadID)
	if !ok || *h.status == domain.StatusArchived {
		if !ok {
			e.warnConvLoadFailureLocked(threadID, "落盘 assistant 消息")
		}
		return domain.Message{}, 0, 0, 0, false
	}
	sm := stampMsg(domain.Message{Role: msg.Role, Blocks: providerBlocksToThread(msg.Blocks)})
	*h.msgs = append(*h.msgs, sm)
	baseRev, rev := e.bumpRevLocked(threadID)
	h.save()
	return sm, len(*h.msgs), baseRev, rev, true
}

// runTools 执行一批 toolcall，返回是否继续 loop。
// 全自动放行直接跑；写操作（非 ReadOnly 工具）前写审计（非文件快照，
// Diff 只是调用描述 JSON，供 UI/单测断言，不做文件回滚）；同 Repo 写互斥。
// 归档封存：入口及每轮检查 archived，跑中被归档即停（与 setStatus 同口径）。
// 增量交接：assistant 已由 acceptAssistant 落盘并单独发 thread.assistant_appended；
// 每个 tool_finished 只带该条 toolresult 与落盘后总条数，前端对齐即 append、不齐回退全量。
// turnBaseMsgs 可选：runLoop 传入本 turn 消息基线，供批次被取消时检查未消费 steer（测试直调可省略）。
