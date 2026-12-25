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

// TestDesktopManifestMatchesRootFile：desktop/wails.yaml 的 project.version 也必须与 VERSION 同步。
// Wails 清单只认三段 semver（YYYY.MM.DD），第四段当日序号写成 build metadata（+N），
// 即 2026.12.24.8 ↔ 2026.12.24+8；漏改会让桌面安装包的 CFBundleShortVersionString 落后。
func TestDesktopManifestMatchesRootFile(t *testing.T) {
	parts := strings.Split(Version, ".")
	if len(parts) != 4 {
		t.Fatalf("version.Version 形态应为 YYYY.MM.DD.N，实际 %q", Version)
	}
	want := strings.Join(parts[:3], ".") + "+" + parts[3]
	raw, err := os.ReadFile("../../desktop/wails.yaml")
	if err != nil {
		t.Fatalf("读 desktop/wails.yaml 失败: %v", err)
	}
	var got []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "version:") {
			continue
		}
		v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "version:")), `"'`)
		if v == want {
			return
		}
		got = append(got, v)
	}
	t.Fatalf("desktop/wails.yaml 的 version 未含 %q（实际 %v）；发版改版本时同步改 VERSION / version.go / desktop/wails.yaml", want, got)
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
