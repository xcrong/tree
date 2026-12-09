package viva

import (
	"runtime"

	"github.com/vivaui/viva/ui"
)

// sendShortcutKeys 返回发送快捷键的实际修饰键：macOS 用 ⌘，其他用 Ctrl。
// 不写死 Cmd，跨平台按 Primary 实际键显示（ui.Primary 语义）。
func sendShortcutKeys() []string {
	if runtime.GOOS == "darwin" {
		return []string{"⌘", "Enter"}
	}
	return []string{"Ctrl", "Enter"}
}

// chat 画底输入：上行多行 TextArea（Grow，IME 原生，随内容最高 6 行）+ 发送按钮（Primary 主操作）；
// 下行 provider Choice（magpie 优先）+ model 文本（同 provider 多 model 预留）+ Kbd 键帽。
// Row 内输入必须 Grow，否则隐形。切换只改 current + 重建引用，
// 热生效不断泵（对账在 Page 尾 applyProviderChangeIfNeeded）。
// 输入去重：只留 placeholder“输入消息…”+Kbd（实际修饰键）+Button 发送，
// 不另起 Text("发送")，空态不提快捷键。
func (m *Model) chat(c ui.C) {
	ui.Column(c).Gap(spaceGap).Pad(spaceGap).PadX(12).Children(func() {
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			ui.TextArea(c, m.DraftPtr(), "Message", "输入消息…").Grow(1).AutoGrow(6)
			if ui.Button(c, "发送").Clicked() {
				m.sendDraft()
			}
		})
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			ui.Text(c, "模型").FontSize(fontAux).Muted()
			ids := m.ProviderIDs()
			if len(ids) == 0 {
				ui.Text(c, "无供应商").FontSize(fontAux).Muted()
			} else {
				ui.Choice(c, m.CurrentProviderPtr(), ids, func(s string) string { return s })
			}
			ui.TextField(c, m.CurrentModelPtr(), "Model", "模型名").Grow(1)
			keys := sendShortcutKeys()
			ui.Kbd(c, keys...)
		})
	})
}
