package domain

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTempWorkspaceDirPlatformAbsolute 守 issue #7：临时工作区须按平台系统临时目录派生。
// 写死 POSIX "/tmp/tree" 在 Windows 不是绝对路径，会被 CreateBranch 的
// filepath.IsAbs 校验拒绝，零 Branch 首启无处说话。
func TestTempWorkspaceDirPlatformAbsolute(t *testing.T) {
	want := filepath.Join(os.TempDir(), "tree")
	if got := TempWorkspaceDir(); got != want {
		t.Fatalf("临时工作区应派生自系统临时目录: got=%q want=%q", got, want)
	}
	if !filepath.IsAbs(TempWorkspaceDir()) {
		t.Fatalf("临时工作区须为绝对路径: %q", TempWorkspaceDir())
	}
	ws, err := EnsureTempWorkspace()
	if err != nil {
		t.Fatalf("建临时工作区失败: %v", err)
	}
	if ws.Path != want {
		t.Fatalf("EnsureTempWorkspace 应返回派生路径: got=%q want=%q", ws.Path, want)
	}
	if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Fatalf("临时工作区目录应存在: fi=%v err=%v", fi, err)
	}
}

func TestValidateThread(t *testing.T) {
	empty := &Thread{ID: "th_1"}
	if err := empty.ValidateThread(); err == nil {
		t.Fatal("空 Kind 应拒绝")
	}
	illegal := &Thread{ID: "th_1", Kind: ThreadKind("evil")}
	if err := illegal.ValidateThread(); err == nil {
		t.Fatal("非法 Kind 应拒绝")
	}
	for _, k := range []ThreadKind{KindWorker, KindExplorer, KindReviewer} {
		ok := &Thread{ID: "th_1", Kind: k}
		if err := ok.ValidateThread(); err != nil {
			t.Fatalf("%s 应合法: %v", k, err)
		}
	}
}

func TestValidateSubThread(t *testing.T) {
	noParent := &SubThread{ID: "th_2", Kind: KindWorker}
	if err := noParent.ValidateSubThread(); err == nil {
		t.Fatal("空 ParentThreadID 应拒绝")
	}
	noKind := &SubThread{ID: "th_2", ParentThreadID: "th_1"}
	if err := noKind.ValidateSubThread(); err == nil {
		t.Fatal("空 Kind 应拒绝")
	}
	illegal := &SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: ThreadKind("evil")}
	if err := illegal.ValidateSubThread(); err == nil {
		t.Fatal("非法 Kind 应拒绝")
	}
	ok := &SubThread{ID: "th_2", ParentThreadID: "th_1", Kind: KindWorker}
	if err := ok.ValidateSubThread(); err != nil {
		t.Fatalf("合法 SubThread 应通过: %v", err)
	}
}

func TestKindSpawnPolicy(t *testing.T) {
	s := &Thread{ID: "th_1", Kind: KindExplorer}
	if err := s.CanSpawnSubThread(); err == nil {
		t.Fatal("explorer 应禁开子")
	}
	r := &Thread{ID: "th_1", Kind: KindReviewer}
	if err := r.CanSpawnSubThread(); err == nil {
		t.Fatal("reviewer 应禁开子")
	}
	w := &Thread{ID: "th_1", Kind: KindWorker}
	if err := w.CanSpawnSubThread(); err != nil {
		t.Fatalf("worker 应可开子: %v", err)
	}
}

func TestRunningSubThreadLimit(t *testing.T) {
	if MaxRunningSubThreads != 4 {
		t.Fatalf("上限应为 4，实际 %d", MaxRunningSubThreads)
	}
	if err := CheckRunningSubThreadLimit(4); err == nil {
		t.Fatal("4 个 running 时第 5 个应拒绝")
	}
	if err := CheckRunningSubThreadLimit(3); err != nil {
		t.Fatalf("3 个时应可跑: %v", err)
	}
}

// 归档语义：archived 禁开子，ValidateThread 不动
// （archived 不改变校验，worker+archived 照过校验）。
func TestArchivedStatus(t *testing.T) {
	a := &Thread{ID: "th_1", Kind: KindWorker, Status: StatusArchived}
	if err := a.CanSpawnSubThread(); err == nil {
		t.Fatal("已归档 Thread 应禁开子")
	}
	if err := a.ValidateThread(); err != nil {
		t.Fatalf("archived 不应影响校验: %v", err)
	}
	w := &Thread{ID: "th_1", Kind: KindWorker, Status: StatusSucceeded}
	if err := w.CanSpawnSubThread(); err != nil {
		t.Fatalf("非归档 worker 应可开子: %v", err)
	}
}

func TestDefaultCWD(t *testing.T) {
	th := &Thread{Kind: KindWorker, Workspaces: []Workspace{{Path: "/w", ReadOnly: true}, {Path: "/w2"}}}
	if cwd, err := th.DefaultCWD(); err != nil || cwd != "/w" {
		t.Fatalf("Thread 应取首个 Workspace（只读仅展示，不卡写），实际 %q %v", cwd, err)
	}
	sub := &SubThread{Kind: KindWorker, Workspaces: []Workspace{{Path: "/s"}}}
	if cwd, err := sub.DefaultCWD(); err != nil || cwd != "/s" {
		t.Fatalf("SubThread 应取首个，实际 %q %v", cwd, err)
	}
	empty := &Thread{Kind: KindWorker}
	if _, err := empty.DefaultCWD(); err == nil {
		t.Fatal("无 Workspace 应报错")
	}
	emptySub := &SubThread{Kind: KindWorker}
	if _, err := emptySub.DefaultCWD(); err == nil {
		t.Fatal("SubThread 无 Workspace 应报错")
	}
}

// TestDefaultCWDRecreatesTempWorkspace 守「临时工作区恒存在」：临时会话工作区是程序分配的，
// OS 会清临时目录，清掉后再解析到它就须幂等补建（用户绑定的目录不自动重建——
// 那是用户侧事实，静默建空目录会掩盖目录被删）。
func TestDefaultCWDRecreatesTempWorkspace(t *testing.T) {
	// 隔离系统临时目录，避免删到真实 /tmp/tree 影响并行包。
	iso := t.TempDir()
	t.Setenv("TMPDIR", iso)
	t.Setenv("TEMP", iso)
	t.Setenv("TMP", iso)
	dir := TempWorkspaceDir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("隔离后的临时工作区应尚不存在: err=%v", err)
	}
	th := &Thread{Kind: KindWorker, Workspaces: []Workspace{{Path: dir}}}
	if cwd, err := th.DefaultCWD(); err != nil || cwd != dir {
		t.Fatalf("Thread 临时工作区应自愈: cwd=%q err=%v", cwd, err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("Thread DefaultCWD 后临时工作区目录应存在: fi=%v err=%v", fi, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("清临时工作区失败: %v", err)
	}
	sub := &SubThread{Kind: KindWorker, Workspaces: []Workspace{{Path: dir}}}
	if cwd, err := sub.DefaultCWD(); err != nil || cwd != dir {
		t.Fatalf("SubThread 临时工作区应自愈: cwd=%q err=%v", cwd, err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("SubThread DefaultCWD 后临时工作区目录应存在: fi=%v err=%v", fi, err)
	}
	gone := filepath.Join(iso, "user-dir-gone")
	u := &Thread{Kind: KindWorker, Workspaces: []Workspace{{Path: gone}}}
	if cwd, err := u.DefaultCWD(); err != nil || cwd != gone {
		t.Fatalf("用户目录应原样返回: cwd=%q err=%v", cwd, err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("用户绑定的目录消失不应被自动重建: err=%v", err)
	}
}
