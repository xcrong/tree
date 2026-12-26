package mcp

import "testing"

// StartBudget 必须随 enabled 台数线性放开：旧值写死 30s（2×connectTimeout）时，
// 3 台慢服务器会顺序各吃 15s，第 3 台在起跑前就撞父预算被掐死。
func TestStartBudgetScalesWithEnabledServers(t *testing.T) {
	cfgs := []ServerConfig{
		{ID: "a", Enabled: true},
		{ID: "b", Enabled: true},
		{ID: "c", Enabled: true},
		{ID: "off", Enabled: false},
	}
	got := StartBudget(cfgs)
	want := 3*connectTimeout + connectTimeout/2
	if got < 3*connectTimeout || got != want {
		t.Fatalf("3 台 enabled 的总预算应 ≥3×connectTimeout，want %v got %v", want, got)
	}
	// 禁用项不计入台数。
	if g := StartBudget([]ServerConfig{{ID: "off", Enabled: false}}); g != connectTimeout+connectTimeout/2 {
		t.Fatalf("无 enabled 服务器时预算应回 1.5×connectTimeout，got %v", g)
	}
}
