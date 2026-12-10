package main

import (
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

// 资产匹配：连字符/下划线/大小写不敏感、tar.gz 优先、无命中中文错。
func TestMatchAsset(t *testing.T) {
	assets := []releaseAsset{
		{Name: "tree-DARWIN-arm64", BrowserDownloadURL: "https://github.com/x", Size: 10},
		{Name: "tree_darwin_arm64.tar.gz", BrowserDownloadURL: "https://github.com/y", Size: 9},
		{Name: "tree-linux-amd64", BrowserDownloadURL: "https://github.com/z", Size: 8},
		{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/w", Size: 7},
		{Name: "tree-darwin-arm64", BrowserDownloadURL: "https://github.com/e", Size: 0}, // size=0 跳过
	}
	got, err := matchAsset(assets, "darwin", "arm64")
	if err != nil {
		t.Fatalf("匹配失败: %v", err)
	}
	if got.Name != "tree_darwin_arm64.tar.gz" {
		t.Fatalf("tar.gz 应优先，实际 %q", got.Name)
	}

	// 无 tar.gz 时裸二进制可装。
	got, err = matchAsset(assets[:1], "darwin", "arm64")
	if err != nil {
		t.Fatalf("裸二进制应可装: %v", err)
	}
	if got.Name != "tree-DARWIN-arm64" {
		t.Fatalf("大小写应不敏感，实际 %q", got.Name)
	}

	// 无命中：中文错且含当前平台。
	_, err = matchAsset(assets, runtime.GOOS, "loong64")
	if err == nil {
		t.Fatal("无命中应报错")
	}
	if !strings.Contains(err.Error(), "loong64") {
		t.Fatalf("错误应含平台信息，实际 %q", err.Error())
	}
}

// checksum 行解析：`sha256  文件名` 双空格、BSD 星号、非法行跳过。
func TestParseChecksums(t *testing.T) {
	data := []byte("# 注释行\n" +
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  tree-darwin-arm64\n" +
		"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855 *tree-darwin-amd64.tar.gz\n" +
		"不是一行合法的校验和\n" +
		"xyz  tree-linux-amd64\n")
	sums := parseChecksums(data)
	if len(sums) != 2 {
		t.Fatalf("应解析出 2 行，实际 %d: %v", len(sums), sums)
	}
	if sums["tree-darwin-arm64"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("裸二进制行解析错: %v", sums)
	}
	if sums["tree-darwin-amd64.tar.gz"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("BSD 星号/大写应归一，实际: %v", sums)
	}
}
