package viva

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/card"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/ui/empty"
	"github.com/vivaui/viva/ui/markdown"
	"github.com/vivaui/viva/ui/messagescroller"
)

// 字阶：标题 15 / 正文 13 / 辅助 11；间距 8；圆角 12。
const (
	fontTitle = float32(15)
	fontBody  = float32(13)
	fontAux   = float32(11)
	spaceGap  = float32(8)
	radiusMsg = float32(12)
)

// messages 画中消息流：messagescroller 承载气泡列，
// user 右蓝 Bubble、assistant 左卡、tool 折叠、status 辅助字；流式增量跟随到底。
// 空态走 empty.View。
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
	m.mu.Lock()
	offset := m.scrollOffset
	if m.follow {
		offset = m.maxOffset
	}
	m.mu.Unlock()
	st := m.stream
	st.Offset = offset
	st.Content = func(cc ui.C) {
		ui.Column(cc).Gap(spaceGap).Pad(spaceGap).FillWidth().Children(func() {
			for i := range msgs {
				m.messageRow(cc, i, msgs[i])
			}
			if streaming != "" {
				m.streamingRow(cc, streaming)
			}
		})
	}
	messagescroller.View(c, "Messages", st).Grow(1)
	g := st.Geometry()
	m.mu.Lock()
	m.maxOffset = g.MaxOffset
	if m.follow {
		m.scrollOffset = g.MaxOffset
	}
	m.mu.Unlock()
}

// messageRow 按角色分发气泡。
func (m *Model) messageRow(c ui.C, i int, msg RenderedMsg) {
	switch msg.Role {
	case "assistant":
		m.assistantBubble(c, i, msg.Text, msg.Meta)
	case "tool":
		m.toolRow(c, i, msg)
	case "reasoning":
		m.reasoningRow(c, i, msg)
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
// meta usage 小字随卡走。
func (m *Model) assistantBubble(c ui.C, i int, text, meta string) {
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		card.View(c, card.Spec{}, func() {
			sel := ui.State[ui.TextSelectionState](c, fmt.Sprintf("sel-%d", i))
			ui.TextSelectionArea(c, sel).Gap(4).Children(func() {
				m.mdRow(c, i, text)
				if meta != "" {
					ui.Text(c, meta).FontSize(fontAux).Muted()
				}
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

// toolRow tool 行：▶/✓ 前缀 + 只读 codeeditor 折叠。
func (m *Model) toolRow(c ui.C, i int, msg RenderedMsg) {
	theme := c.Theme()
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
	title := fmt.Sprintf("%s %s", prefix, msg.Text)
	ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
		ui.Column(c).MaxWidthPercent(92).FillWidth().Radius(radiusMsg).
			Background(theme.Muted).Pad(spaceGap).PadX(12).Children(func() {
			ui.Collapsible(c, st, title, func() {
				m.codeRow(c, i, msg.Text)
			})
		})
	})
}

// reasoningRow 思考折叠行。
func (m *Model) reasoningRow(c ui.C, i int, msg RenderedMsg) {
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
			ui.Collapsible(c, st, "思考过程", func() {
				ui.Wrap(c, msg.Text).FontSize(fontAux).Muted()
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

// dangerTint 供外部复用（设置页错误行）。
func dangerTint(theme *gfx.Theme) gfx.Color {
	fill := theme.Danger
	fill.Alpha *= 0.10
	if theme.Background.Red < 0.5 {
		fill.Alpha *= 2
	}
	return fill
}
