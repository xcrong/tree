// 中央记录 tab（次 tab）：内容是 active 分支会话记录。
// 来源即 Model.feed（Hydrate 回填含重启历史，不另调 Engine）。
// 顶栏 Tool Activity 条保留（读 toolMode 同字段）；气泡 messages.go 三档口径不动，
// 藏到次 tab（默认文件，次 tab 记录/气泡）。
package viva

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
)

// 中央 tab：files 默认工作区文件，record 会话记录，bubbles 旧气泡（保留回归）。
const (
	centerTabFiles   = "files"
	centerTabRecord  = "record"
	centerTabBubbles = "bubbles"
)

func centerTabLabel(s string) string {
	switch s {
	case centerTabBubbles:
		return "气泡"
	case centerTabRecord:
		return "记录"
	default:
		return "文件"
	}
}

// CenterTabPtr 供中央 Tabs 绑定，声明即写值。
func (m *Model) CenterTabPtr() *string { return &m.centerTab }

func (m *Model) activeCenter() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.centerTab == centerTabBubbles {
		return centerTabBubbles
	}
	if m.centerTab == centerTabRecord {
		return centerTabRecord
	}
	return centerTabFiles
}

// centerTabs 是中央 tab 条：默认文件，次 tab 记录（editor）/气泡（旧 messages）。
func (m *Model) centerTabs(c ui.C) {
	ui.Tabs(c, m.CenterTabPtr(), []string{centerTabFiles, centerTabRecord, centerTabBubbles}, centerTabLabel)
}

// RecordText 是中央 editor 的文本底稿（feed + toolMode 过滤 + 流式尾巴），供 view 与单测。
// 口径：user/assistant 正文原样，tool 只留名字行（✓/▶ 前缀），reasoning 原样；
// toolMode 只管 tool 行：standard 全露、collapse 组收成一行标题、latest 组只露最新；
// 单条 tool 不成组时恒露标题（与气泡 toolRow 标题一致）；user/assistant/reasoning/status 恒露。
func (m *Model) RecordText() string {
	msgs := m.Messages()
	m.mu.Lock()
	mode := m.toolMode
	streaming := m.streamBuf
	m.mu.Unlock()
	if mode == "" {
		mode = toolModeStandard
	}
	return renderRecordText(msgs, mode, streaming)
}

func renderRecordText(feed []RenderedMsg, mode, streaming string) string {
	var sb strings.Builder
	for i := 0; i < len(feed); {
		if groupableTool(feed[i]) {
			j := i
			for j < len(feed) && groupableTool(feed[j]) {
				j++
			}
			if j-i >= 2 {
				writeToolGroupText(&sb, feed[i:j], mode)
				i = j
				continue
			}
		}
		writeRecordRow(&sb, feed[i])
		i++
	}
	if strings.TrimSpace(streaming) != "" {
		sb.WriteString("[assistant*]\n")
		sb.WriteString(streaming)
		if !strings.HasSuffix(streaming, "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// writeToolGroupText 按三档写连续 tool 组：组头恒在（与气泡同串 "Tool Activity · N"），
// standard 组头+逐行，collapse 只留组头，latest 组头+最新一行。单测按串断言。
func writeToolGroupText(sb *strings.Builder, members []RenderedMsg, mode string) {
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
	sb.WriteString(fmt.Sprintf("%s Tool Activity · %d\n\n", prefix, len(members)))
	switch mode {
	case toolModeCollapse:
		return
	case toolModeLatest:
		writeToolLine(sb, members[len(members)-1])
	default:
		for _, msg := range members {
			writeToolLine(sb, msg)
		}
	}
}

func writeToolLine(sb *strings.Builder, msg RenderedMsg) {
	prefix := "▶"
	if msg.ToolDone {
		prefix = "✓"
	}
	sb.WriteString(fmt.Sprintf("[tool %s] %s\n\n", prefix, msg.Text))
}

func writeRecordRow(sb *strings.Builder, msg RenderedMsg) {
	switch msg.Role {
	case "user":
		sb.WriteString("[user]\n")
		sb.WriteString(msg.Text)
		sb.WriteString("\n\n")
	case "assistant":
		sb.WriteString("[assistant]\n")
		sb.WriteString(msg.Text)
		if strings.TrimSpace(msg.Meta) != "" {
			sb.WriteString("\n" + msg.Meta)
		}
		sb.WriteString("\n\n")
	case "tool":
		writeToolLine(sb, msg)
	case "reasoning":
		sb.WriteString("[reasoning]\n")
		sb.WriteString(msg.Text)
		sb.WriteString("\n\n")
	case "status":
		if msg.IsErr {
			sb.WriteString("[error] ")
		} else {
			sb.WriteString("[status] ")
		}
		sb.WriteString(msg.Text)
		sb.WriteString("\n\n")
	default:
		// agent/subagent/subagent_done 等展示层角色：原样保留，不丢（标题即内容）。
		sb.WriteString(fmt.Sprintf("[%s]\n", msg.Role))
		sb.WriteString(msg.Text)
		sb.WriteString("\n\n")
	}
}

// recordView 画中央记录：Tool Activity 条（同字段）+ 只读 codeeditor。
// editor 文本即 RecordText（feed 已由 Hydrate 回填，分支切换经 syncActiveFeed 换 feed）。
// 只读先行：ReadOnly + Wrap，不接 IME（Text nil）；Grow 占满中央列；
// follow 时 Reveal 到尾，滚后按 Code.ScrollY/Max 回写 follow（贴底语义与 Scroll 一致）。
func (m *Model) recordView(c ui.C) {
	msgs := m.Messages()
	streaming := m.StreamingText()
	total, pending := toolCounts(msgs)
	// 切换条先声明：Choice 声明即写值，下面同帧读到的就是新档。
	m.toolActivityBar(c, total, pending)
	m.mu.Lock()
	mode := m.toolMode
	follow := m.follow
	m.mu.Unlock()
	if mode == "" {
		mode = toolModeStandard
	}
	text := renderRecordText(msgs, mode, streaming)
	rec := m.record
	if rec == nil {
		return
	}
	// 新内容且之前贴底：先 Reveal 到尾，本帧即见底（codeeditor 自带滚动）。
	if text != rec.Snapshot.Value && follow {
		rec.Code.Reveal(len(text))
	}
	rec.Snapshot.Value = text
	rec.Snapshot.ReadOnly = true
	rec.Snapshot.Wrap = true
	rec.Snapshot.LineNumbers = false
	rec.Snapshot.ShowCaret = false
	if text == "" {
		rec.Snapshot.Placeholder = "还没有消息：在下方输入开始，Cmd+Enter 发送"
	} else {
		rec.Snapshot.Placeholder = ""
	}
	codeeditor.View(c, "会话记录", rec).Grow(1).FillWidth()
	// 回写滚动观测：沿用 messages 的 follow/scrollOffset/maxOffset 语义，
	// 旧滚动单测（offset/max/follow）继续有效。
	scrollY := rec.Code.ScrollY()
	maxY := rec.Code.MaxScrollY()
	if maxY < 0 {
		maxY = 0
	}
	if scrollY < 0 {
		scrollY = 0
	}
	if scrollY > maxY {
		scrollY = maxY
	}
	m.mu.Lock()
	m.scrollOffset = scrollY
	m.maxOffset = maxY
	// 贴底即 follow；用户上滚即 detach，滚回底部自动回附。
	m.follow = maxY <= 0 || scrollY >= maxY-1
	m.mu.Unlock()
}
