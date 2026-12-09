package viva

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/card"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/ui/empty"
	"github.com/vivaui/viva/ui/markdown"
)

// 字阶：标题 15 / 正文 13 / 辅助 11；间距 8；圆角 12。
const (
	fontTitle = float32(15)
	fontBody  = float32(13)
	fontAux   = float32(11)
	spaceGap  = float32(8)
	radiusMsg = float32(12)
)

// Tool Activity 三档（对齐 Delta）：standard 连续 tool 行收组、collapse 连 feed
// 自身的折叠一起折、latest 组里只露最新一条。user/assistant 正文永远直接可见，
// 不受档位影响（正文不是折叠项）。
const (
	toolModeStandard = "standard"
	toolModeCollapse = "collapse"
	toolModeLatest   = "latest"
)

// toolModes 是 Choice 的档位顺序，与 Delta 的展示顺序一致。
var toolModes = []string{toolModeStandard, toolModeCollapse, toolModeLatest}

// toolModeLabel 给 Choice 档位配 Delta 同名标签。
func toolModeLabel(mode string) string {
	switch mode {
	case toolModeCollapse:
		return "Collapse All"
	case toolModeLatest:
		return "Show Latest"
	default:
		return "Standard"
	}
}

// messages 画中消息流：ui.Scroll 承载气泡列（引擎自带 Follow 贴底），顶部
// Tool Activity 切换条，user 右蓝 Bubble、assistant 左卡、tool 分组折叠、status 辅助字；
// 流式增量跟随到底。空态走 empty.View。
//
// 滚动链路（根因备忘）：旧 messagescroller 是 ScrollAt 受控区，wheel 经
// Config.OnScroll 分发——本仓 main/tests 均未接线，滚轮天然失灵；且手工
// follow 用“上帧 maxOffset 快照”当本帧 Offset，内容变高后当帧仍画在旧位，
// 又无 RequestFrame，下帧永不来，底部被 composer 盖住。改用 ui.Scroll 后
// RouteWheel 直达（无需外部接线），Follow 由引擎在 layout 内 pin 到新尾，
// 单帧即贴底；model 的 follow/scrollOffset/maxOffset 只做回写观测。
func (m *Model) messages(c ui.C) {
	msgs := m.Messages()
	streaming := m.StreamingText()
	if len(msgs) == 0 && streaming == "" {
		empty.View(c, empty.Spec{
			Title:       "还没有消息",
			Description: "在下方输入开始对话，Cmd+Enter 发送",
		}, nil).Grow(1)
		return
	}
	// 切换条先声明：Choice 声明即写值，下面同帧读到的 mode 就是刚选中的档。
	total, pending := toolCounts(msgs)
	m.toolActivityBar(c, total, pending)
	m.mu.Lock()
	follow := m.follow
	mode := m.toolMode
	m.mu.Unlock()
	if mode == "" {
		mode = toolModeStandard
	}
	area := ui.Scroll(c).Grow(1).FillWidth().Follow(follow).AlwaysScrollbars()
	area.Children(func() {
		ui.Column(c).Gap(spaceGap).Pad(spaceGap).FillWidth().Children(func() {
			m.messageBlocks(c, msgs, mode)
			if streaming != "" {
				m.streamingRow(c, streaming)
			}
		})
	})
	st := area.ScrollState()
	m.mu.Lock()
	m.scrollOffset = st.Offset
	m.maxOffset = st.Max()
	atEnd := st.AtEnd()
	// 引擎 Follow 在用户上滚时 detach、滚回底部自动回附；回写只做观测同步。
	m.follow = atEnd || (follow && st.Following())
	needFrame := m.follow && !atEnd
	m.mu.Unlock()
	if needFrame {
		c.Canvas().RequestFrame()
	}
}

// toolActivityBar 是消息流顶部的 Tool Activity 控制条：三档 Choice + 计数 Badge，
// 有工具在跑时加 Spinner（Spinner 自己排帧，空闲不画）。
// Choice 声明即写值（绑定 &m.toolMode），切档在同一帧生效。
func (m *Model) toolActivityBar(c ui.C, total, pending int) {
	ui.Row(c).FillWidth().Gap(spaceGap).PadX(12).PadY(4).Items(ui.Center).Children(func() {
		ui.Text(c, "Tool Activity").FontSize(fontAux).Muted()
		ui.Choice(c, m.ToolModePtr(), toolModes, toolModeLabel)
		switch {
		case pending > 0:
			ui.Spinner(c)
			ui.Badge(c, fmt.Sprintf("%d 进行中", pending)).FontSize(fontAux)
		case total > 0:
			ui.Badge(c, fmt.Sprintf("%d", total)).FontSize(fontAux)
		}
	})
}

// foldHeader 是一处折叠的两种画法：standard/latest 交给 Collapsible（点开合），
// collapse 只画标题、不画开合——连 feed 自身的折叠（思考/exchange/subagent）一起折。
// 只画标题时不碰 state.Open，切回 standard 就恢复用户原来的开合状态。
func foldHeader(c ui.C, st *ui.CollapsibleState, mode, title string, content func()) {
	if mode == toolModeCollapse {
		ui.Text(c, title).FontSize(fontBody)
		return
	}
	ui.Collapsible(c, st, title, content)
}

// messageBlocks 把 feed 切成可声明块：连续 N≥2 的 agent 行收进一个
// exchange 折叠组，连续 N≥2 的 tool 行收进一个 Tool Activity 组，其余行逐行按角色渲染。
// 下标一律用原 feed 下标，保证 md/code/collapsible 等行缓存 append-only 稳定。
func (m *Model) messageBlocks(c ui.C, msgs []RenderedMsg, mode string) {
	for i := 0; i < len(msgs); {
		switch {
		case msgs[i].Role == "agent":
			j := i
			for j < len(msgs) && msgs[j].Role == "agent" {
				j++
			}
			if j-i >= 2 {
				m.exchangeGroup(c, i, msgs[i:j], mode)
				i = j
				continue
			}
		case groupableTool(msgs[i]):
			j := i
			for j < len(msgs) && groupableTool(msgs[j]) {
				j++
			}
			if j-i >= 2 {
				m.toolActivityGroup(c, i, msgs[i:j], mode)
				i = j
				continue
			}
		}
		m.messageRow(c, i, msgs[i], mode)
		i++
	}
}

// groupableTool 是能进 Tool Activity 组的行：subagent 前缀的 tool 行走独立卡，不并组。
func groupableTool(msg RenderedMsg) bool {
	if msg.Role != "tool" {
		return false
	}
	_, isSub := subagentToolName(msg.Text)
	return !isSub
}

// toolCounts 数 Tool Activity 管的 tool 行：total 与仍在跑（未 done）的 pending。
// subagent 前缀的 tool 行不归它管，不计入。
func toolCounts(msgs []RenderedMsg) (total, pending int) {
	for _, msg := range msgs {
		if !groupableTool(msg) {
			continue
		}
		total++
		if !msg.ToolDone {
			pending++
		}
	}
	return total, pending
}

// messageRow 按角色分发气泡。新增 agent/subagent 系角色只做展示层折叠，
// 不改 engine 事件与 feed 口径（见 model.go ApplyEvent）。
func (m *Model) messageRow(c ui.C, i int, msg RenderedMsg, mode string) {
	switch msg.Role {
	case "assistant":
		m.assistantBubble(c, i, msg.Text, msg.Meta)
	case "agent":
		// 单条 agent 行不成组时与 assistant 同卡，保证可见。
		m.assistantBubble(c, i, msg.Text, msg.Meta)
	case "subagent":
		name, detail := splitNameBody(msg.Text)
		m.subagentCard(c, i, name, detail, msg.Meta, false, mode)
	case "subagent_done":
		name, detail := splitNameBody(msg.Text)
		m.subagentCard(c, i, name, detail, msg.Meta, true, mode)
	case "tool":
		if name, ok := subagentToolName(msg.Text); ok {
			m.subagentCard(c, i, name, msg.Text, msg.Meta, msg.ToolDone, mode)
		} else {
			m.toolRow(c, i, msg, mode)
		}
	case "reasoning":
		m.reasoningRow(c, i, msg, mode)
	case "status":
		if msg.IsErr {
			m.errorBar(c, msg.Text)
		} else {
			ui.Text(c, msg.Text).FontSize(fontAux).Muted()
		}
	default:
		m.userBubble(c, msg.Text)
	}
}

// userBubble 用户右蓝气泡：ui.Bubble 原生蓝 + 右对齐。
func (m *Model) userBubble(c ui.C, text string) {
	ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
		ui.Bubble(c, text, ui.BubblePrimary)
	})
}

// assistantBubble 左卡气泡：card.View 承载 + markdown 富渲染，
// 正文包进 TextSelectionArea 可拖选复制（state 按行缓存，append-only 下标稳定），
// meta usage 小字随卡走；正文里若提到分支（[label](branch:x)/裸 branch:x），
// 卡底配“进分支”按钮——markdown 的 safeLink 只放行 http(s)/mailto，
// branch: 目标按正文渲染，导航走按钮（同一 enterBranch 通路）。
func (m *Model) assistantBubble(c ui.C, i int, text, meta string) {
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		card.View(c, card.Spec{}, func() {
			sel := ui.State[ui.TextSelectionState](c, fmt.Sprintf("sel-%d", i))
			ui.TextSelectionArea(c, sel).Gap(4).Children(func() {
				m.mdRow(c, i, text)
				if meta != "" {
					ui.Text(c, meta).FontSize(fontAux).Muted()
				}
				m.branchChips(c, i, text)
			})
		}).FillWidth().MaxWidthPercent(92)
	})
}

// streamingRow 打字机行：与 assistant 同卡，末尾光标，Scroll.Follow 贴底。
func (m *Model) streamingRow(c ui.C, text string) {
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		card.View(c, card.Spec{}, func() {
			sel := ui.State[ui.TextSelectionState](c, "sel-stream")
			ui.TextSelectionArea(c, sel).Gap(4).Children(func() {
				m.mdRow(c, -1, text+"▍")
			})
		}).FillWidth().MaxWidthPercent(92)
	})
}

// toolRow 单条 tool 行：▶/✓ 前缀 + 只读 codeeditor 折叠；不成组时裹一层哑卡。
func (m *Model) toolRow(c ui.C, i int, msg RenderedMsg, mode string) {
	theme := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			m.toolFold(c, i, msg, mode)
		})
	})
}

// toolFold 是 tool 行本体（组内行直接复用，不再叠一层哑卡）：
// 折叠详情里放只读 codeeditor，state 按原 feed 下标存 toolOpen。
func (m *Model) toolFold(c ui.C, i int, msg RenderedMsg, mode string) {
	m.mu.Lock()
	st, ok := m.toolOpen[i]
	if !ok {
		st = &ui.CollapsibleState{}
		m.toolOpen[i] = st
	}
	m.mu.Unlock()
	prefix := "▶"
	if msg.ToolDone {
		prefix = "✓"
	}
	foldHeader(c, st, mode, fmt.Sprintf("%s %s", prefix, msg.Text), func() {
		m.codeRow(c, i, msg.Text)
	})
}

// toolActivityGroup 把连续 tool 行收进一个 Tool Activity 组：
// standard 逐行可点开合，collapse 只剩组头（foldHeader 已折），
// latest 只画组内最新一行；组头自带 ▶/✓ 与步数，append-only 下标当 key。
func (m *Model) toolActivityGroup(c ui.C, start int, members []RenderedMsg, mode string) {
	theme := c.Theme()
	m.mu.Lock()
	st, ok := m.toolGroup[start]
	if !ok {
		// 新组默认展开：Standard 下工具行直接可读，用户可手动折起。
		st = &ui.CollapsibleState{Open: true}
		m.toolGroup[start] = st
	}
	m.mu.Unlock()
	done := 0
	for _, msg := range members {
		if msg.ToolDone {
			done++
		}
	}
	prefix := "▶"
	if done == len(members) {
		prefix = "✓"
	}
	title := fmt.Sprintf("%s Tool Activity · %d", prefix, len(members))
	first := 0
	if mode == toolModeLatest && len(members) > 1 {
		first = len(members) - 1
	}
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			foldHeader(c, st, mode, title, func() {
				for k := first; k < len(members); k++ {
					m.toolFold(c, start+k, members[k], mode)
				}
			})
		})
	})
}

// reasoningRow 思考折叠行。
func (m *Model) reasoningRow(c ui.C, i int, msg RenderedMsg, mode string) {
	theme := c.Theme()
	m.mu.Lock()
	st, ok := m.reasonOpen[i]
	if !ok {
		st = &ui.CollapsibleState{}
		m.reasonOpen[i] = st
	}
	m.mu.Unlock()
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			foldHeader(c, st, mode, "思考过程", func() {
				ui.Wrap(c, msg.Text).FontSize(fontAux).Muted()
			})
		})
	})
}

// subagentCard SubAgent 折叠卡：创建时标题 "Subagent created: <名> ›"，
// 完成后 "✓ Subagent <名> 回来：<Summary 一行>"；展开露 Goal/Kind/状态/进分支。
// state 走 ui.State（key 与 toolOpen/reasonOpen 行空间不重叠），默认收起；
// Collapse All 档下只画标题（foldHeader），切回 Standard 恢复原开合。
func (m *Model) subagentCard(c ui.C, i int, name, detail, meta string, done bool, mode string) {
	theme := c.Theme()
	title := fmt.Sprintf("Subagent created: %s ›", name)
	if done {
		sum := firstLine(detail)
		if sum == "" {
			sum = firstLine(meta)
		}
		if sum == "" {
			sum = "完成"
		}
		title = fmt.Sprintf("✓ Subagent %s 回来：%s", name, sum)
	}
	st := ui.State[ui.CollapsibleState](c, fmt.Sprintf("sub-%d", i))
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			foldHeader(c, st, mode, title, func() {
				if detail != "" {
					m.mdRow(c, i, detail)
					m.branchChips(c, i, detail)
				}
				if bv, ok := m.findBranch(name); ok {
					ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
						ui.Text(c, "●").Color(kindColor(theme, bv)).FontSize(fontAux)
						ui.Text(c, string(bv.Kind)).FontSize(fontAux).Muted()
						if s := statusText(string(bv.Status)); s != "" {
							ui.Text(c, s).FontSize(fontAux).Muted()
						}
						if ui.Button(c.KeyInt(i), "进分支").Clicked() {
							m.enterBranch(bv.ID)
						}
					})
				}
				if meta != "" {
					ui.Text(c, meta).FontSize(fontAux).Muted()
				}
			})
		})
	})
}

// exchangeGroup 连续 agent 间消息折叠组："Exchanged N agent messages ›"，
// 展开后逐条同 assistant 卡渲染；Collapse All 档下只画标题（foldHeader）。
// key 取组首 feed 下标，append-only 稳定。
func (m *Model) exchangeGroup(c ui.C, start int, members []RenderedMsg, mode string) {
	theme := c.Theme()
	title := fmt.Sprintf("Exchanged %d agent messages ›", len(members))
	st := ui.State[ui.CollapsibleState](c, fmt.Sprintf("exch-%d", start))
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			foldHeader(c, st, mode, title, func() {
				for k, msg := range members {
					m.assistantBubble(c, start+k, msg.Text, msg.Meta)
				}
			})
		})
	})
}

// errorBar 失败红条。
func (m *Model) errorBar(c ui.C, text string) {
	theme := c.Theme()
	fill := theme.Danger
	fill.Alpha *= 0.10
	if theme.Background.Red < 0.5 {
		fill.Alpha *= 2
	}
	ui.Row(c).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Radius(radiusMsg).
			Background(fill).Border(1, theme.Danger).Pad(spaceGap).PadX(12).Children(func() {
			ui.Wrap(c, text).FontSize(fontBody).Color(theme.Danger)
		})
	})
}

// mdRow 画一行 assistant 文本，State 按行号缓存，append-only 下标稳定。
// i==-1 为流式行，用独立 State 避免与已落盘行复用。
// 行内链接可点：只吃落在链接上的 PointerUp（LinkIndex 回查编号，Link 取目标），
// branch: 前缀或裸分支 ID/Goal 精确命中则进分支；外链与其他事件一律放行，
// 不干扰 TextSelectionArea 拖选与 Scroll wheel。
func (m *Model) mdRow(c ui.C, i int, text string) {
	key := i
	if i < 0 {
		key = -1
	}
	m.mu.Lock()
	st, ok := m.md[key]
	if !ok {
		st = &markdown.State{}
		m.md[key] = st
	}
	m.mu.Unlock()
	st.Source = text
	st.Style.Size = fontBody
	st.Style.LineHeight = fontBody * 1.625
	st.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
		if ev.Kind != gfx.PointerUp {
			return gfx.EventResult{}
		}
		idx, ok := st.LinkIndex(ev.Target)
		if !ok {
			return gfx.EventResult{}
		}
		if id, ok := m.resolveBranchLink(st.Link(idx)); ok {
			m.enterBranch(id)
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{}
	}
	h := st.Height()
	if h < 24 {
		h = 24
	}
	markdown.View(c, fmt.Sprintf("assistant-%d", key), st).FillWidth().Height(h)
}

// codeRow 画一行 tool 调用，只读 codeeditor。
func (m *Model) codeRow(c ui.C, i int, text string) {
	m.mu.Lock()
	ed, ok := m.code[i]
	if !ok {
		ed = &codeeditor.Editor{}
		m.code[i] = ed
	}
	m.mu.Unlock()
	ed.Snapshot.Value = text
	ed.Snapshot.ReadOnly = true
	ed.Snapshot.Wrap = true
	codeeditor.View(c, fmt.Sprintf("tool-%d", i), ed).FillWidth().Height(96)
}

// branchChips 正文里的分支入口按钮：扫描 [label](branch:x) 与裸 branch:x
// token，精确命中分支 ID/Goal 即配一个“进分支：<Goal> ›”按钮（点进对应分支）。
// markdown 的 safeLink 只放行 http(s)/mailto，branch: 按正文渲染，
// 故导航走这里的按钮；http 外链不配按钮、不误触。
// key 取行号+序号，feed append-only 下标稳定；按钮在 TextSelectionArea 内
// 照常收 press（复用其“内容可点”语义）。
func (m *Model) branchChips(c ui.C, row int, text string) {
	active := m.ActiveBranchID()
	seen := map[string]bool{}
	k := 0
	for _, name := range branchMentionTokens(text) {
		bv, ok := m.findBranch(name)
		if !ok || bv.ID == active || seen[bv.ID] {
			continue
		}
		seen[bv.ID] = true
		if ui.Button(c.Key(fmt.Sprintf("br-%d-%d", row, k)), "进分支："+bv.Goal+" ›").Clicked() {
			m.enterBranch(bv.ID)
		}
		k++
	}
}

// branchMentionTokens 捡正文里的 branch: token（[label](branch:x) 与裸 token 通吃），
// 取冒号后到空白或 )]>\"' 之一为止；返回去重前的原序。
func branchMentionTokens(text string) []string {
	var out []string
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], "branch:")
		if j < 0 {
			break
		}
		rest := text[i+j+len("branch:"):]
		end := strings.IndexAny(rest, " \t\n\r)]>\"'，。，；、！？!?,;:")
		var tok string
		if end < 0 {
			tok = rest
			i = len(text)
		} else {
			tok = rest[:end]
			i = i + j + len("branch:") + end + 1
		}
		if tok = strings.TrimSpace(tok); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// findBranchByName 按分支 ID 或 Goal 精确匹配，供 subagent 卡与分支链接用。
func (m *Model) findBranch(name string) (BranchView, bool) {
	for _, b := range m.Branches() {
		if b.ID == name || b.Goal == name {
			return b, true
		}
	}
	return BranchView{}, false
}

// enterBranch 切到指定分支：输入与顶栏跟过去（page 下帧生效）。
// sidebar List 目前只读，消息流里的分支入口（subagent 卡按钮/markdown 分支链接）走这里。
func (m *Model) enterBranch(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.branches {
		if b.ID == id {
			m.branchID = id
			m.status = "分支：" + b.Goal
			return
		}
	}
}

// resolveBranchLink 把 markdown 链接目标解成 inner branch id：
// "branch:<id-or-goal>" 前缀或裸 ID/Goal 精确匹配；对不上返回 false，
// 调用方放行（外链不吞）。
func (m *Model) resolveBranchLink(dest string) (string, bool) {
	name := strings.TrimSpace(dest)
	if rest, ok := strings.CutPrefix(name, "branch:"); ok {
		name = strings.TrimSpace(rest)
	}
	if name == "" {
		return "", false
	}
	if bv, ok := m.findBranch(name); ok {
		return bv.ID, true
	}
	return "", false
}

// subagentToolName 把 tool 行名解成 subagent 卡：前缀 subagent（大小写不敏感），
// 后接冒号/空格/横杠+名字；裸 "subagent" 则整行当名。非 subagent 工具返回 false，
// 调用方保持原 toolRow 折叠不变。
func subagentToolName(text string) (string, bool) {
	t := strings.TrimSpace(text)
	const prefix = "subagent"
	if len(t) < len(prefix) || !strings.EqualFold(t[:len(prefix)], prefix) {
		return "", false
	}
	rest := strings.TrimLeft(strings.TrimSpace(t[len(prefix):]), ":：-–—· ")
	if rest == "" {
		return t, true
	}
	return rest, true
}

// splitNameBody 首行当名、余下当详情（Goal/Summary 体）。
func splitNameBody(text string) (name, body string) {
	t := strings.TrimSpace(text)
	if t == "" {
		return "subagent", ""
	}
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		name, body = strings.TrimSpace(t[:i]), strings.TrimSpace(t[i+1:])
	} else {
		name, body = t, ""
	}
	if name == "" {
		name = "subagent"
	}
	return name, body
}

// firstLine 取首行（折叠标题里的 Summary 一行）。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// dangerTint 供外部复用（设置页错误行）。
func dangerTint(theme *gfx.Theme) gfx.Color {
	fill := theme.Danger
	fill.Alpha *= 0.10
	if theme.Background.Red < 0.5 {
		fill.Alpha *= 2
	}
	return fill
}
