package transport

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gitStatusTestRepo 建真实 git 仓：git 不可用直接 Skip。
func gitStatusTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q")
	gitCmd(t, dir, "config", "user.name", "tree-test")
	gitCmd(t, dir, "config", "user.email", "tree-test@example.com")
	gitCmd(t, dir, "config", "commit.gpgsign", "false")
	gitCmd(t, dir, "config", "core.autocrlf", "false")
	return dir
}

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v 失败: %v\n%s", args, err, out)
	}
}

func writeGitFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, dir string) {
	t.Helper()
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-q", "-m", "init")
}

func TestCollectGitStatusUntrackedLines(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "tracked.txt", "one\ntwo\nthree\n")
	commitAll(t, dir)

	// 已跟踪未暂存：改一行（+1/-1）再加一行（+1）=> +2/-1。
	writeGitFile(t, dir, "tracked.txt", "one\ntwo changed\nthree\nfour\n")
	writeGitFile(t, dir, "untracked.txt", "a\nb\nc\n")
	writeGitFile(t, dir, "sub/nested.txt", "x\ny\n")

	dto := collectGitStatus(context.Background(), dir)
	if !dto.IsGit {
		t.Fatalf("IsGit=false, dto=%+v", dto)
	}
	if dto.Insertions != 7 {
		t.Errorf("Insertions=%d, want 7 (tracked 2 + untracked 3 + sub 2)", dto.Insertions)
	}
	if dto.Deletions != 1 {
		t.Errorf("Deletions=%d, want 1 (untracked 删除恒 0)", dto.Deletions)
	}
	// status 口径不变：untracked.txt 与折叠的 sub/ 各一条。
	if dto.Untracked != 2 {
		t.Errorf("Untracked=%d, want 2", dto.Untracked)
	}
}

func TestCollectGitStatusUntrackedSubdirExpanded(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "tracked.txt", "one\n")
	commitAll(t, dir)

	writeGitFile(t, dir, "sub/deep/a.txt", "1\n2\n")
	writeGitFile(t, dir, "sub/b.txt", "3\n")

	dto := collectGitStatus(context.Background(), dir)
	if dto.Insertions != 3 {
		t.Errorf("Insertions=%d, want 3 (子目录未追踪逐文件展开)", dto.Insertions)
	}
	if dto.Deletions != 0 {
		t.Errorf("Deletions=%d, want 0", dto.Deletions)
	}
}

func TestCollectGitStatusUntrackedBinaryAndIgnored(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, ".gitignore", "*.log\n")
	writeGitFile(t, dir, "tracked.txt", "one\n")
	commitAll(t, dir)

	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{'a', 0, 'b', '\n', 'c', '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, dir, "ignored.log", "1\n2\n3\n4\n5\n")
	writeGitFile(t, dir, "text.txt", "1\n2\n")

	dto := collectGitStatus(context.Background(), dir)
	if dto.Insertions != 2 {
		t.Errorf("Insertions=%d, want 2 (二进制跳过、.gitignore 忽略)", dto.Insertions)
	}
	if dto.Deletions != 0 {
		t.Errorf("Deletions=%d, want 0", dto.Deletions)
	}
}

func TestCollectGitStatusUntrackedNoTrailingNewline(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "tracked.txt", "one\n")
	commitAll(t, dir)

	writeGitFile(t, dir, "partial.txt", "a\nb") // 末行无换行 => 2 行
	writeGitFile(t, dir, "single.txt", "only")  // => 1 行
	writeGitFile(t, dir, "empty.txt", "")       // => 0 行
	writeGitFile(t, dir, "crlf.txt", "a\r\nb\r\n")

	dto := collectGitStatus(context.Background(), dir)
	if dto.Insertions != 5 {
		t.Errorf("Insertions=%d, want 5 (2+1+0+2)", dto.Insertions)
	}
}

func TestCollectGitStatusStagedUntrackedNotDoubleCounted(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "tracked.txt", "one\n")
	commitAll(t, dir)

	writeGitFile(t, dir, "new.txt", "a\nb\nc\n")
	gitCmd(t, dir, "add", "new.txt")

	dto := collectGitStatus(context.Background(), dir)
	if dto.Insertions != 3 {
		t.Errorf("Insertions=%d, want 3 (--cached 计一次，不再按未追踪加一遍)", dto.Insertions)
	}
	if dto.Deletions != 0 {
		t.Errorf("Deletions=%d, want 0", dto.Deletions)
	}
	if dto.Staged != 1 || dto.Untracked != 0 {
		t.Errorf("Staged=%d Untracked=%d, want 1/0", dto.Staged, dto.Untracked)
	}
}

// 空仓（还没有提交）取历史必须回空列表而非报错；非英文 locale 下 git 报错文案会本地化，
// 不能靠错误子串判空仓（回归：曾因显式传 HEAD 且匹配英文报错失败）。
func TestCollectGitHistoryEmptyRepo(t *testing.T) {
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("LANG", "zh_CN.UTF-8")
	dir := gitStatusTestRepo(t)

	entries, err := collectGitHistory(context.Background(), dir, 50)
	if err != nil {
		t.Fatalf("空仓取历史报错: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("entries=%d, want 0", len(entries))
	}
}
