package updater

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 版本比较：去 v、等长补零、非法回 0。
func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.2.0", -1},
		{"0.2.0", "0.1.0", 1},
		{"v0.2.0", "0.2.0", 0},   // 去 v
		{"v0.1.0", "v0.2.0", -1}, // tag 形态
		{"0.2", "0.2.0", 0},      // 等长补零
		{"1.0", "0.9.9", 1},
		{"0.10.0", "0.9.9", 1}, // 数字比非字典比
		{"abc", "0.0.0", 0},    // 非法回 0
		{"0.1.x", "0.1.0", 0},  // 非法段回 0
		{"", "", 0},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

// 资产匹配：连字符/下划线/大小写不敏感、size=0 跳过、无命中中文错。
func TestMatchAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "tree-DARWIN-arm64", BrowserDownloadURL: "https://github.com/x", Size: 10},
		{Name: "tree_linux_amd64", BrowserDownloadURL: "https://github.com/z", Size: 8},
		{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/w", Size: 7},
		{Name: "tree-darwin-arm64", BrowserDownloadURL: "https://github.com/e", Size: 0}, // size=0 跳过
	}
	got, err := matchAsset(assets, "darwin", "arm64")
	if err != nil {
		t.Fatalf("匹配失败: %v", err)
	}
	if got.Name != "tree-DARWIN-arm64" {
		t.Fatalf("大小写应不敏感，实际 %q", got.Name)
	}

	got, err = matchAsset(assets, "linux", "amd64")
	if err != nil {
		t.Fatalf("下划线应可匹配: %v", err)
	}
	if got.Name != "tree_linux_amd64" {
		t.Fatalf("下划线应不敏感，实际 %q", got.Name)
	}

	// 无命中：中文错且含当前平台。
	_, err = matchAsset(assets, runtime.GOOS, "loong64")
	if err == nil {
		t.Fatal("无命中应报错")
	}
	if !strings.Contains(err.Error(), "loong64") {
		t.Fatalf("错误应含平台信息，实际 %q", err.Error())
	}

	// 防御加固：checksums 文本/压缩包不得被当成更新二进制，精确裸二进制名优先。
	clean := []ReleaseAsset{
		{Name: "checksums-darwin-arm64.txt", BrowserDownloadURL: "https://github.com/c", Size: 10},
		{Name: "tree-darwin-arm64.tar.gz", BrowserDownloadURL: "https://github.com/a", Size: 20},
		{Name: "tool-darwin-arm64", BrowserDownloadURL: "https://github.com/b", Size: 30},
		{Name: "TREE_DARWIN_ARM64", BrowserDownloadURL: "https://github.com/exact", Size: 40},
	}
	got, err = matchAsset(clean, "darwin", "arm64")
	if err != nil || got.Name != "TREE_DARWIN_ARM64" {
		t.Fatalf("应精确匹配裸二进制名，实际 %q err=%v", got.Name, err)
	}
	if _, err := matchAsset(clean[:2], "darwin", "arm64"); err == nil {
		t.Fatal("仅非二进制资产时应报错")
	}
}

// 下载白名单：按 host:port 剥端口，IPv6 字面量不得误放行。
func TestAllowedDownloadHost(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"github.com", true},
		{"github.com:443", true},
		{"objects.githubusercontent.com:443", true},
		{"[2606:4700:90:0:f22e:fbec:5bed:a9b9]:443", false},
		{"[::1]:443", false},
		{"[::1]", false},
		{"github.com.evil.com", false},
		{"evil.com:443", false},
	} {
		if got := allowedDownloadHost(c.host); got != c.want {
			t.Errorf("allowedDownloadHost(%q)=%v want %v", c.host, got, c.want)
		}
	}
}

// 自建清单（Worker）把资产地址改写成同域 /download/...：下载白名单得放行清单同域，
// 其余仍拒；UPDATE_MANIFEST_URL 覆盖后按覆盖的 host 放行（默认 host 不再放行）。
func TestDownloadHostAllowedFollowsManifestHost(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"update.tree.xcrong.me", true},
		{"update.tree.xcrong.me:443", true},
		{"github.com", true},
		{"objects.githubusercontent.com:443", true},
		{"update.tree.xcrong.me.evil.com", false},
		{"evil.com", false},
		{"", false},
	} {
		if got := downloadHostAllowed(c.host); got != c.want {
			t.Errorf("downloadHostAllowed(%q)=%v want %v", c.host, got, c.want)
		}
	}
	t.Setenv(updateManifestEnv, "https://mirror.example.com:8443/latest")
	if !downloadHostAllowed("mirror.example.com") {
		t.Fatal("覆盖清单的 host 应放行下载")
	}
	if downloadHostAllowed("update.tree.xcrong.me") {
		t.Fatal("覆盖清单后默认 host 不应再放行")
	}
}

// checksum 行解析：`sha256  文件名` 双空格、BSD 星号、非法行跳过。
func TestParseChecksums(t *testing.T) {
	data := []byte("# 注释行\n" +
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  tree-darwin-arm64\n" +
		"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855 *tree-darwin-amd64\n" +
		"不是一行合法的校验和\n" +
		"xyz  tree-linux-amd64\n")
	sums := parseChecksums(data)
	if len(sums) != 2 {
		t.Fatalf("应解析出 2 行，实际 %d: %v", len(sums), sums)
	}
	if sums["tree-darwin-arm64"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("裸二进制行解析错: %v", sums)
	}
	if sums["tree-darwin-amd64"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("BSD 星号/大写应归一，实际: %v", sums)
	}
}

// 缺陷 1 复现：checksums.txt 存在但缺本资产行时，旧实现 return nil 静默跳过校验，
// 与「有则必验」契约矛盾；必须报错中止。
func TestVerifyChecksumMissingAssetLineFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tree-darwin-arm64")
	if err := os.WriteFile(path, []byte("unverified-binary"), 0o644); err != nil {
		t.Fatalf("写下载物失败: %v", err)
	}
	sums := map[string]string{
		"tree-linux-amd64": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	if err := verifyChecksum(path, sums, "tree-darwin-arm64"); err == nil {
		t.Fatal("checksums.txt 缺本资产行应报错，不能跳过校验")
	}
}

// 缺陷 3 复现：按语义化版本，四段数值可比、预发布低于正式版。
func TestCompareVersionSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.11.0-rc1", "v0.11.0", -1},
		{"v0.11.0", "v0.11.0-rc1", 1},
		{"v0.11.0.1", "v0.11.0", 1},
		{"v0.11.0", "v0.11.0.1", -1},
		{"v0.11.0-rc1", "v0.11.0-rc2", -1},
		{"v0.11.0-beta.2", "v0.11.0-beta.11", -1},
		{"v0.11.0", "v0.11.0", 0},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}
