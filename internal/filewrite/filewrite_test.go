package filewrite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 换实现（tmp+rename）后最容易丢的两个 os.WriteFile 可见语义：已有文件的权限位、
// symlink 写穿。两个都得锁死——裸 rename 会分别把 0755 降成 0644、把链接换成普通文件。
func TestWriteAtomicModePreservesExistingPerm(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomicMode(dst, []byte("new"), 0o644, 0o755); err != nil {
		t.Fatalf("原子写失败: %v", err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "new" {
		t.Fatalf("内容未更新: %q", data)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("已有文件权限位应保留 0755，实际 %v (%v)", fi.Mode().Perm(), err)
	}

	// 新文件用调用方给的默认权限。
	fresh := filepath.Join(dir, "new.txt")
	if err := WriteAtomicMode(fresh, []byte("x"), 0o644, 0o755); err != nil {
		t.Fatalf("新建文件失败: %v", err)
	}
	if fi, err := os.Stat(fresh); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("新文件权限应为 0644，实际 %v (%v)", fi.Mode().Perm(), err)
	}
}

// WriteAtomic 的敏感数据口径不变：覆写已有宽松文件也要收紧到 0600。
func TestWriteAtomicForces0600(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "secret.json")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(dst, []byte("new"), 0o700); err != nil {
		t.Fatalf("原子写失败: %v", err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("WriteAtomic 应强制 0600，实际 %v (%v)", fi.Mode().Perm(), err)
	}
}

func TestWriteAtomicModeWritesThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(real, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}
	if err := WriteAtomicMode(link, []byte("new"), 0o644, 0o755); err != nil {
		t.Fatalf("写穿 symlink 失败: %v", err)
	}
	li, err := os.Lstat(link)
	if err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink 必须保留为 symlink，实际 %v (%v)", li.Mode(), err)
	}
	if data, _ := os.ReadFile(real); string(data) != "new" {
		t.Fatalf("链接目标内容未更新: %q", data)
	}
}

// 悬空链接（目标还不存在）：也要写到链接目标，不能把链接替换成普通文件。
func TestWriteAtomicModeDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "missing.txt")
	link := filepath.Join(dir, "dangling.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}
	if err := WriteAtomicMode(link, []byte("new"), 0o644, 0o755); err != nil {
		t.Fatalf("写悬空链接失败: %v", err)
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("悬空链接必须保留为 symlink，实际 %v (%v)", li.Mode(), err)
	}
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Fatalf("悬空链接目标应被创建并写入: %q", data)
	}
}

// 可写目录里的只读文件（0444）：os.WriteFile 打开目标会 EACCES，工具写不应借 rename 绕过只读位。
// 修复前必挂：rename 无视目标文件权限位，静默替换并保留 0444。
func TestWriteAtomicModeRejectsReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无视文件权限，跳过只读文件用例")
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "ro.txt")
	if err := os.WriteFile(dst, []byte("original"), 0o444); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dst, 0o644) }()
	err := WriteAtomicMode(dst, []byte("clobber"), 0o644, 0o755)
	if err == nil {
		t.Fatalf("只读文件应写失败（对齐 os.WriteFile 的 EACCES）")
	}
	if data, rerr := os.ReadFile(dst); rerr != nil || string(data) != "original" {
		t.Fatalf("失败后原文件应保持不变: %q (%v)", data, rerr)
	}
}

// 悬空链接指向「父目录都不存在」的目标：os.WriteFile 会 ENOENT，不得顺手 MkdirAll 出目标父目录。
// 修复前必挂：followSymlink 返回目标词法路径后 writeAtomic 对其父目录 MkdirAll，凭空建出 missing/sub。
func TestWriteAtomicModeDanglingSymlinkMissingParent(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "dangling.txt")
	target := filepath.Join(dir, "missing", "sub", "target.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}
	if err := WriteAtomicMode(link, []byte("new"), 0o644, 0o755); err == nil {
		t.Fatalf("悬空链接目标父目录不存在时应失败（ENOENT），实际写成功")
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("不得为悬空链接目标自动创建父目录 missing，实际 stat err=%v", err)
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("失败后链接应保持原样: %v (%v)", li.Mode(), err)
	}
}

// WriteAtomic（敏感数据）绝不写穿 symlink：0905f47 之前的语义是 rename 替换链接本身，
// 链接指向的外部文件原样不动。若写穿，任何能在配置目录放链接的人都能把敏感写重定向到任意目标。
func TestWriteAtomicDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "secret.json")
	if err := os.WriteFile(real, []byte("old-real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}
	if err := WriteAtomic(link, []byte("secret"), 0o700); err != nil {
		t.Fatalf("WriteAtomic 失败: %v", err)
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("链接本身应被替换为普通文件，实际 %v (%v)", li.Mode(), err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("替换后文件应为 0600，实际 %v (%v)", fi.Mode().Perm(), err)
	}
	if data, _ := os.ReadFile(link); string(data) != "secret" {
		t.Fatalf("链接位置应写入新内容: %q", data)
	}
	if data, _ := os.ReadFile(real); string(data) != "old-real" {
		t.Fatalf("链接目标不得被敏感写改动: %q", data)
	}
	if fi, err := os.Stat(real); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("链接目标权限不得被改动: %v (%v)", fi.Mode().Perm(), err)
	}
}

func assertNoTmpLeft(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("临时文件泄漏: %s", e.Name())
		}
	}
}

// 成功与失败路径都不许把 .tmp-* 留在用户目录里。
func TestWriteAtomicNoTmpLeftover(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "a.txt")
	if err := WriteAtomicMode(dst, []byte("ok"), 0o644, 0o755); err != nil {
		t.Fatalf("原子写失败: %v", err)
	}
	assertNoTmpLeft(t, dir)

	// 失败路径：目标是个目录 → rename 失败，tmp 必须清掉且目录原样。
	asDir := filepath.Join(dir, "iamdir")
	if err := os.MkdirAll(filepath.Join(asDir, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomicMode(asDir, []byte("x"), 0o644, 0o755); err == nil {
		t.Fatalf("目标是目录时应失败")
	}
	assertNoTmpLeft(t, dir)
	if _, err := os.Stat(filepath.Join(asDir, "keep")); err != nil {
		t.Fatalf("失败不应影响目标原状: %v", err)
	}
}

// 写到只读目录失败时，既有 dst 内容必须一字不变。
func TestWriteAtomicFailureKeepsExistingContent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无视目录权限，跳过只读目录用例")
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(dst, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()

	if err := WriteAtomicMode(dst, []byte("clobber"), 0o644, 0o755); err == nil {
		t.Fatalf("只读目录应写失败")
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "original" {
		t.Fatalf("失败后原文件应保持不变: %q (%v)", data, err)
	}
}
