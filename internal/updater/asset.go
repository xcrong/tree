package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// normalizeAssetName 归一化资产名：小写、`_` 统一为 `-`。
func normalizeAssetName(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "_", "-")
}

// updateNonBinaryExts 明确排除的非目标资产扩展（按后缀匹配，含多段压缩扩展）。
var updateNonBinaryExts = []string{
	".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz",
	".zip", ".7z", ".rar", ".gz", ".bz2", ".xz",
	".txt", ".md", ".json", ".yaml", ".yml", ".toml",
	".sha256", ".sha512", ".sha1", ".md5", ".sum", ".sig", ".asc", ".sbom",
	".deb", ".rpm", ".dmg", ".pkg", ".msi", ".apk",
}

func isNonBinaryAsset(name string) bool {
	norm := normalizeAssetName(name)
	if strings.Contains(norm, "checksum") {
		return true
	}
	for _, ext := range updateNonBinaryExts {
		if strings.HasSuffix(norm, ext) {
			return true
		}
	}
	return false
}

// matchAsset 在 release 资产中找当前平台的裸二进制：先精确匹配 `tree-<goos>-<goarch>[.exe]`，
// 再在含 goos+goarch 的资产中排除归档/校验/文本等非二进制扩展后取第一个 size>0 项；
// 无命中回中文错（含当前平台）。
func matchAsset(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, error) {
	wantOS := normalizeAssetName(goos)
	wantArch := normalizeAssetName(goarch)
	exact := "tree-" + wantOS + "-" + wantArch
	if wantOS == "windows" {
		exact += ".exe"
	}
	for _, a := range assets {
		if a.Size <= 0 || normalizeAssetName(a.Name) != exact {
			continue
		}
		return a, nil
	}
	for _, a := range assets {
		if a.Size <= 0 || isNonBinaryAsset(a.Name) {
			continue
		}
		norm := normalizeAssetName(a.Name)
		if !strings.Contains(norm, wantOS) || !strings.Contains(norm, wantArch) {
			continue
		}
		return a, nil
	}
	return ReleaseAsset{}, fmt.Errorf("当前平台 %s/%s 暂无可用更新资产", goos, goarch)
}

// parseChecksums 解析 `sha256  文件名` 行式（BSD `-`/`*` 前缀兼容），
// 回 文件名->小写 hex；非法行跳过。
func parseChecksums(data []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum, name := strings.ToLower(fields[0]), fields[len(fields)-1]
		name = strings.TrimPrefix(name, "*")
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		out[name] = sum
	}
	return out
}

// verifyChecksum 校验下载物：sums 中按资产名找期望 hash（含大小写/路径归一化兜底）；
// checksums.txt 存在但缺本资产行时必须报错，不得 fail-open。
func verifyChecksum(path string, sums map[string]string, assetName string) error {
	want, ok := sums[assetName]
	if !ok {
		// 文件名大小写/路径差异兜底：归一化后再找一遍
		for k, v := range sums {
			if normalizeAssetName(k) == normalizeAssetName(assetName) {
				want, ok = v, true
				break
			}
		}
	}
	if !ok {
		return fmt.Errorf("checksums.txt 缺少资产 %s 的校验和，拒绝安装未校验的更新", assetName)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("打开下载物失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("计算校验和失败: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("校验和不匹配（资产 %s），拒绝安装", assetName)
	}
	return nil
}
