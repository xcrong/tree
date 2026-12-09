package viva

import (
	"strings"

	"github.com/vivaui/viva/ui"
)

// runningStatus 顶栏是否在跑：turn/tool 事件把 status 置 running… 前缀。
func runningStatus(s string) bool {
	return strings.HasPrefix(s, "running")
}

// topbar 画瘦顶栏：分支名 + 状态 + usage 小字，跑中时缀 Spinner。
// 供应商切换已下沉到 composer。
func (m *Model) topbar(c ui.C) {
	branches := m.Branches()
	active := m.ActiveBranchID()
	title := "tree"
	for _, b := range branches {
		if b.ID == active {
			title = b.Goal
			break
		}
	}
	status := m.StatusLine()
	ui.Row(c).Gap(spaceGap).PadX(12).PadY(6).Items(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(fontTitle).Bold().Ellipsis().Grow(1)
		if runningStatus(status) {
			ui.Spinner(c)
		}
		ui.Text(c, status).FontSize(fontAux).Muted()
		if u := m.UsageLine(); u != "" {
			ui.Text(c, u).FontSize(fontAux).Muted()
		}
	})
}
