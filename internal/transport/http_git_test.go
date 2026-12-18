package transport

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// gitStatusTestRepo 建真实 git 仓：git 不可用直接 Skip。
func gitStatusTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	return dir
}

// initGitRepo 在已建好的目录里 git init + 固定提交身份（测试不依赖用户全局 git 配置）。
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "init", "-q")
	gitCmd(t, dir, "config", "user.name", "tree-test")
	gitCmd(t, dir, "config", "user.email", "tree-test@example.com")
	gitCmd(t, dir, "config", "commit.gpgsign", "false")
	gitCmd(t, dir, "config", "core.autocrlf", "false")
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

// gitTestServer 造只含一个 Thread 的服务：工作区指向 dir，供 git 接口测试直调 handler。
func gitTestServer(t *testing.T, dir string) (*Server, string) {
	t.Helper()
	srv, fake, _ := newTestServer()
	b, err := fake.CreateBranch(context.Background(), "git-test", []domain.Workspace{{Path: dir}})
	if err != nil {
		t.Fatal(err)
	}
	th := fake.CreateThreadWithProviderEffort(context.Background(), "git-test", b.Workspaces, "", "", "")
	return srv, th.ID
}

// installFakeGit 把假 git 脚本放到 PATH 最前面，让 git 调用走脚本可控的时序。
// 假脚本依赖 POSIX sh/touch，Windows 下不可执行，跳过（真实 git 用例照常跑）。
func installFakeGit(t *testing.T, dir, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("假 git 依赖 POSIX sh 脚本，Windows 下跳过时序注入用例")
	}
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// waitForFile 等假 git 的某个标记文件出现（最多 2s）。
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待标记文件超时：%s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 写操作一旦开始就不能跟着浏览器连接取消：exec.CommandContext 的默取消是 SIGKILL，
// 半途被杀会留下 .git/index.lock / 半写索引。假 git 在写命令里睡一会儿再落 done：
// 请求上下文中途取消后 done 仍须出现，且回包成功。
func TestGitViewWriteSurvivesRequestCancel(t *testing.T) {
	dir := gitStatusTestRepo(t)
	fakeBin := t.TempDir()
	started := filepath.Join(fakeBin, "started")
	done := filepath.Join(fakeBin, "done")
	installFakeGit(t, fakeBin, fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
  if [ "$a" = "--git-dir" ]; then echo .git; exit 0; fi
done
touch '%s'
sleep 0.4
touch '%s'
exit 0
`, started, done))
	srv, id := gitTestServer(t, dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"paths":["a.txt"]}`)).WithContext(ctx)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		srv.gitStage(rec, req)
	}()
	waitForFile(t, started)
	cancel()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("取消后写操作未在超时内结束")
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("请求取消后写命令被中断（done 标记缺失）: %v; 响应=%s", err, rec.Body.String())
	}
	if rec.Code != http.StatusOK {
		t.Errorf("写操作应成功 200，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
}

// pull/push 写口同样要脱离请求取消：pull 命令中途取消后仍须跑完并回 200，
// 写后状态刷新也不能因为请求 ctx 已取消把缓存写成 IsGit=false。
func TestGitWriteActionSurvivesRequestCancel(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git 不可用")
	}
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "a.txt", "a\n")
	commitAll(t, dir)
	fakeBin := t.TempDir()
	started := filepath.Join(fakeBin, "started")
	done := filepath.Join(fakeBin, "done")
	installFakeGit(t, fakeBin, fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
  if [ "$a" = "pull" ]; then
    touch '%s'
    sleep 0.4
    touch '%s'
    exit 0
  fi
done
exec '%s' "$@"
`, started, done, realGit))
	srv, id := gitTestServer(t, dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		srv.gitWriteAction(rec, req, "pull")
	}()
	waitForFile(t, started)
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 pull 未在超时内结束")
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("请求取消后 pull 被中断（done 标记缺失）: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("pull 应成功 200，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	if dto, ok := getGitCache(dir); !ok || !dto.IsGit {
		t.Errorf("写后状态缓存被取消污染: ok=%v dto=%+v", ok, dto)
	}
}

// combined 写口必须把 stderr 带进失败原因：无 upstream 的 pull 原因只在 stderr，
// 只收 stdout 会退化成「拉取失败：exit status 1」。
func TestGitPullFailureReportsStderr(t *testing.T) {
	dir := gitStatusTestRepo(t)
	writeGitFile(t, dir, "a.txt", "a\n")
	commitAll(t, dir)
	t.Setenv("LC_ALL", "C")
	t.Setenv("LANG", "C")
	srv, id := gitTestServer(t, dir)

	req := httptest.NewRequest(http.MethodPost, "/api/threads/"+id+"/git/pull", nil)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	srv.gitPull(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("无 upstream 的 pull 应 400，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "no tracking information") {
		t.Errorf("失败原因没带 git stderr：%s", body)
	}
}

// worktree add 的路径必须落在该 Thread 的 workspace 内且不在 .git 下：越界路径要 400
// 且磁盘上真的没创建出来；工作区内合法路径仍能成功。
func TestGitWorktreeAddPathStaysInWorkspace(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	initGitRepo(t, repo)
	writeGitFile(t, repo, "a.txt", "a\n")
	commitAll(t, repo)
	srv, id := gitTestServer(t, repo)

	post := func(action, path string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"action":%q,"path":%q,"branch":""}`, action, path)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		srv.gitWorktree(rec, req)
		return rec
	}

	cases := []struct{ name, path, created string }{
		{"相对越界", "../outside-wt", filepath.Join(base, "outside-wt")},
		{"绝对越界", filepath.Join(base, "abs-wt"), filepath.Join(base, "abs-wt")},
		{".git 内", ".git/wt", filepath.Join(repo, ".git", "wt")},
	}
	for _, tc := range cases {
		rec := post("add", tc.path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s：path=%q 应 400，实际 %d 体=%s", tc.name, tc.path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "工作区") {
			t.Errorf("%s：错误文案没说清允许范围：%s", tc.name, rec.Body.String())
		}
		if _, err := os.Stat(tc.created); err == nil {
			t.Errorf("%s：越界路径真的被创建出来了：%s", tc.name, tc.created)
			_ = os.RemoveAll(tc.created)
		}
	}

	rec := post("add", "wt-ok")
	if rec.Code != http.StatusOK {
		t.Fatalf("工作区内合法路径应成功：%d 体=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "wt-ok", ".git")); err != nil {
		t.Errorf("工作树未创建在工作区内：%v", err)
	}
}

// remove 与 add 同一口径：git 里已登记但落在 workspace 外的工作树也不能经本接口删除。
func TestGitWorktreeRemoveRejectsOutsideWorkspace(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	initGitRepo(t, repo)
	writeGitFile(t, repo, "a.txt", "a\n")
	commitAll(t, repo)
	outside := filepath.Join(base, "outside-wt")
	gitCmd(t, repo, "worktree", "add", outside)
	srv, id := gitTestServer(t, repo)

	body := fmt.Sprintf(`{"action":"remove","path":%q,"force":true}`, outside)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	srv.gitWorktree(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("工作区外的已登记工作树应被拒，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("越界工作树目录被删掉了：%v", err)
	}
}
