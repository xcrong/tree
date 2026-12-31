package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

// TestConfigVisionTriStateRoundTrip 守 config.toml 的 vision=true / vision=false / 缺省三态往返：
// 显式 false 不被 omitempty 吞掉，缺省保持 nil。
func TestConfigVisionTriStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key = "k"
[[providers.a.model_profiles]]
id = "on"
vision = true
[[providers.a.model_profiles]]
id = "off"
vision = false
[[providers.a.model_profiles]]
id = "unset"

[defaults]
provider = "a"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	a, err := Find(cfg.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	check := func(label, id string, want *bool) {
		t.Helper()
		pr := a.ProfileFor(id)
		if pr == nil {
			t.Fatalf("%s 档案缺失", id)
		}
		if (pr.Vision == nil) != (want == nil) || (want != nil && *pr.Vision != *want) {
			t.Fatalf("%s vision 应为 %v，实际 %v", label, want, pr.Vision)
		}
	}
	check("加载 true", "on", boolPtr(true))
	check("加载 false", "off", boolPtr(false))
	check("加载缺省", "unset", nil)

	p2 := filepath.Join(dir, "roundtrip.toml")
	if err := SaveConfigFile(p2, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	raw, err := os.ReadFile(p2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "vision = false") || !strings.Contains(string(raw), "vision = true") {
		t.Fatalf("显式 vision 假值未落盘: %s", raw)
	}
	back, err := LoadConfigFileFull(p2)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	a2, err := Find(back.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	check2 := func(label, id string, want *bool) {
		t.Helper()
		pr := a2.ProfileFor(id)
		if pr == nil {
			t.Fatalf("%s 档案缺失", id)
		}
		if (pr.Vision == nil) != (want == nil) || (want != nil && *pr.Vision != *want) {
			t.Fatalf("%s 往返后 vision 应为 %v，实际 %v", label, want, pr.Vision)
		}
	}
	check2("往返 true", "on", boolPtr(true))
	check2("往返 false", "off", boolPtr(false))
	check2("往返缺省", "unset", nil)
}

// TestSupportsVisionTriState 守运行时默认：nil/缺省或档案缺失默认支持，仅显式 false 关闭。
func TestSupportsVisionTriState(t *testing.T) {
	p := NewChatProvider("http://x", "a", "k", nil)
	p.ModelProfiles = []ModelProfile{
		{ID: "nil"},
		{ID: "on", Vision: boolPtr(true)},
		{ID: "off", Vision: boolPtr(false)},
	}
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"nil", true}, {"on", true}, {"off", false}, {"missing", true},
	} {
		if got := SupportsVision(p, tc.model); got != tc.want {
			t.Errorf("SupportsVision(%q)=%v，期望 %v", tc.model, got, tc.want)
		}
	}
	if SupportsVision(nil, "a") {
		t.Fatal("nil provider 应回 false")
	}
}

// TestVisionFromModalities 守发现详情视觉三态推导。
func TestVisionFromModalities(t *testing.T) {
	for _, tc := range []struct {
		mods []string
		want *bool
	}{
		{nil, nil},
		{[]string{}, nil},
		{[]string{"text", " IMAGE "}, boolPtr(true)},
		{[]string{"text"}, boolPtr(false)},
		{[]string{"video"}, boolPtr(false)},
	} {
		got := VisionFromModalities(tc.mods)
		if (got == nil) != (tc.want == nil) || (tc.want != nil && *got != *tc.want) {
			t.Errorf("VisionFromModalities(%v)=%v，期望 %v", tc.mods, got, tc.want)
		}
	}
}

// TestIsImageRejection 守拒图判定：点名图片+不支持语义才算，普通错误不误判。
func TestIsImageRejection(t *testing.T) {
	yes := []string{
		"400: this model does not support image input",
		"image_url is not supported by this model",
		"vision is unsupported for text-only model",
		"invalid image: multimodal not supported",
	}
	for _, s := range yes {
		if !IsImageRejection(errString(s)) {
			t.Errorf("应判拒图: %q", s)
		}
	}
	no := []string{
		"400: invalid request, missing field messages",
		"image file too large, max 20MB",
		"rate limit exceeded",
	}
	for _, s := range no {
		if IsImageRejection(errString(s)) {
			t.Errorf("不应判拒图: %q", s)
		}
	}
	if IsImageRejection(nil) {
		t.Error("nil 不应判拒图")
	}
}

type errString string

func (e errString) Error() string { return string(e) }
