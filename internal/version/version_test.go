package version

import (
	"os"
	"strings"
	"testing"
)

// 版本漂移守卫：根 VERSION 与 Go 变量必须一致（信任边界：发布物版本号唯一）。
func TestVersionMatchesRootFile(t *testing.T) {
	raw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatalf("读根 VERSION 失败: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != Version {
		t.Fatalf("版本不一致：VERSION=%q，version.Version=%q（请同时修改两处）", got, Version)
	}
}

func TestUserAgentShape(t *testing.T) {
	ua := UserAgent()
	if !strings.HasPrefix(ua, Product+"/") {
		t.Fatalf("UA 形态非法: %q", ua)
	}
	if strings.TrimPrefix(ua, Product+"/") == "" {
		t.Fatalf("UA 缺少版本号: %q", ua)
	}
}
