package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// updateDesktopMaxExtract 限制解压总量，防恶意归档把磁盘打满。
const updateDesktopMaxExtract = 250 << 20

// safeArchivePath 把归档条目名落到 dest 下，并拒绝任何越界路径（zip-slip/tar-slip）：
// 绝对路径、父目录穿越、盘符、NUL 与越出 dest 的目标均拒收。
func safeArchivePath(dest, name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("归档条目名非法: %q", name)
	}
	clean := path.Clean(strings.ReplaceAll(name, "\\", "/"))
	if strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") ||
		(len(clean) >= 2 && clean[1] == ':') || filepath.VolumeName(filepath.FromSlash(clean)) != "" {
		return "", fmt.Errorf("归档条目越界: %s", name)
	}
	target := filepath.Join(dest, filepath.FromSlash(clean))
	rel, err := filepath.Rel(dest, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("归档条目越界: %s", name)
	}
	return target, nil
}

// checkExtractedTarget 确认解压后的目标产物存在、是常规文件且保有至少 wantPerm 权限。
func checkExtractedTarget(dest, wantRel string, wantPerm os.FileMode) error {
	target, err := safeArchivePath(dest, wantRel)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("归档缺少可执行产物 %s: %w", wantRel, err)
	}
	if info.IsDir() || info.Mode().Perm()&wantPerm != wantPerm {
		return fmt.Errorf("归档产物 %s 不是可执行文件（权限 %o）", wantRel, info.Mode().Perm())
	}
	return nil
}

// extractZipUpdate 解压 zip 到 dest：逐条防越界、拒符号链接、保留 unix 权限，
// 并对 wantRel 至少补到 wantPerm（如 macOS Contents/MacOS/TreeAgent 0755）。
func extractZipUpdate(archive, dest, wantRel string, wantPerm os.FileMode) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("打开 zip 更新包失败: %w", err)
	}
	defer r.Close()
	var total int64
	for _, f := range r.File {
		target, err := safeArchivePath(dest, f.Name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		clean := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		switch {
		case mode&os.ModeSymlink != 0:
			return fmt.Errorf("归档含符号链接，拒绝安装: %s", f.Name)
		case f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/"):
			perm := mode.Perm()
			if perm == 0 {
				perm = 0o755
			}
			if err := os.MkdirAll(target, perm); err != nil {
				return fmt.Errorf("建归档目录失败: %w", err)
			}
			continue
		case !mode.IsRegular():
			return fmt.Errorf("归档含不支持的条目类型: %s", f.Name)
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o644
		}
		if clean == wantRel {
			perm |= wantPerm
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("建归档目录失败: %w", err)
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("读取归档条目 %s 失败: %w", f.Name, err)
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
		if err != nil {
			_ = rc.Close()
			return fmt.Errorf("写归档条目 %s 失败: %w", f.Name, err)
		}
		n, err := io.Copy(out, io.LimitReader(rc, updateDesktopMaxExtract-total+1))
		_ = rc.Close()
		cerr := out.Close()
		if err != nil {
			return fmt.Errorf("解压条目 %s 失败: %w", f.Name, err)
		}
		if cerr != nil {
			return fmt.Errorf("落盘条目 %s 失败: %w", f.Name, cerr)
		}
		total += n
		if total > updateDesktopMaxExtract {
			return fmt.Errorf("归档解压超过 %dMB 上限", updateDesktopMaxExtract>>20)
		}
		// umask 可能抹掉执行位，显式 chmod 保住归档里的 unix mode。
		if err := os.Chmod(target, perm); err != nil {
			return fmt.Errorf("设置归档条目权限失败: %w", err)
		}
	}
	return checkExtractedTarget(dest, wantRel, wantPerm)
}

// extractTarGzUpdate 解压 tar.gz 到 dest：与 zip 同样的越界/类型/权限/总量防护。
func extractTarGzUpdate(archive, dest, wantRel string, wantPerm os.FileMode) error {
	f, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 更新包失败: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 gzip 流失败: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读 tar 条目失败: %w", err)
		}
		target, err := safeArchivePath(dest, hdr.Name)
		if err != nil {
			return err
		}
		clean := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		switch hdr.Typeflag {
		case tar.TypeDir:
			perm := hdr.FileInfo().Mode().Perm()
			if perm == 0 {
				perm = 0o755
			}
			if err := os.MkdirAll(target, perm); err != nil {
				return fmt.Errorf("建归档目录失败: %w", err)
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
		default:
			return fmt.Errorf("归档含不支持的条目类型: %s", hdr.Name)
		}
		perm := hdr.FileInfo().Mode().Perm()
		if perm == 0 {
			perm = 0o644
		}
		if clean == wantRel {
			perm |= wantPerm
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("建归档目录失败: %w", err)
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
		if err != nil {
			return fmt.Errorf("写归档条目 %s 失败: %w", hdr.Name, err)
		}
		n, err := io.Copy(out, io.LimitReader(tr, updateDesktopMaxExtract-total+1))
		cerr := out.Close()
		if err != nil {
			return fmt.Errorf("解压条目 %s 失败: %w", hdr.Name, err)
		}
		if cerr != nil {
			return fmt.Errorf("落盘条目 %s 失败: %w", hdr.Name, cerr)
		}
		total += n
		if total > updateDesktopMaxExtract {
			return fmt.Errorf("归档解压超过 %dMB 上限", updateDesktopMaxExtract>>20)
		}
		if err := os.Chmod(target, perm); err != nil {
			return fmt.Errorf("设置归档条目权限失败: %w", err)
		}
	}
	return checkExtractedTarget(dest, wantRel, wantPerm)
}
