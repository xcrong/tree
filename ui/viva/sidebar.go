package viva

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// kindColor 给 Kind 上色：worker=Accent，scout=Success，
// reviewer=Danger，Depth0 根筐=Mute。
func kindColor(theme *gfx.Theme, bv BranchView) gfx.Color {
	if bv.Depth == 0 {
		return theme.MutedForeground
	}
	switch bv.Kind {
	case "scout":
		return theme.Success
	case "reviewer":
		return theme.Danger
	default:
		return theme.Accent
	}
}

// statusText 侧栏辅助态。
func statusText(s string) string {
	switch s {
	case "running":
		return "跑中"
	case "succeeded":
		return ""
	case "failed":
		return "失败"
	case "cancelled":
		return "取消"
	case "pending":
		return ""
	default:
		return string(s)
	}
}

// sidebar 画左树：Branch(0/1/2) 三级 + Workspace 角标 + Kind 色点。
// List 虚拟化，只声明可见行，长列表不用 Scroll+for。
// 底部分段切页：ui.Tabs（💬 对话 / ⚙ 设置），Theme 跟 PageConfig走。
func (m *Model) sidebar(c ui.C) {
	theme := c.Theme()
	branches := m.Branches()
	active := m.ActiveBranchID()
	ui.Column(c).Width(240).Background(theme.Card).Pad(spaceGap).Gap(spaceGap).Children(func() {
		ui.Text(c, "tree").FontSize(fontTitle).Bold()
		ui.Text(c, "Branches").FontSize(fontAux).Muted()
		ui.List(c, &m.branchList, len(branches), func(row ui.ListRow) {
			bv := branches[row.Index]
			el := row.Element.Pad(6).PadX(spaceGap).Gap(spaceGap).Items(ui.Center).Radius(spaceGap)
			if bv.ID == active {
				el.Background(theme.Hover)
			}
			ui.Text(row.C, strings.Repeat("  ", bv.Depth)+"●").Color(kindColor(theme, bv)).FontSize(fontBody)
			ui.Text(row.C, bv.Goal).Grow(1).Ellipsis().FontSize(fontBody)
			if st := statusText(string(bv.Status)); st != "" {
				box := ui.Text(row.C, st).FontSize(fontAux)
				if st == "失败" {
					box.Color(theme.Danger)
				} else {
					box.Muted()
				}
			}
			ui.Badge(row.C, fmt.Sprintf("%d", bv.Workspaces)).FontSize(fontAux)
		}).Label("Branches").Grow(1)
		ui.Tabs(c, m.PagePtr(), []string{"chat", "settings"}, func(s string) string {
			if s == "settings" {
				return "⚙ 设置"
			}
			return "💬 对话"
		})
	})
}
