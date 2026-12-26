package domain

import (
	"os"
	"path/filepath"
	"testing"
)

// StateStore 的 Close 契约是「按打开句柄幂等」：同一句柄重复 Close 只算一次，
// 不得再扣共享项的引用计数。
// 修复前必失败依据：旧实现让同 key 的第二次 Open 返回同一个 *StateStore 指针，
// 于是 h1.Close() 两次把 refs 从 2 扣到 0 直接关库——h2 的 LoadAllMeta 返回 database not open 必红。
func TestStateStoreCloseTwiceDoesNotStealOtherHandleRef(t *testing.T) {
	dir := t.TempDir()
	h1, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	h2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("同目录二次打开失败: %v", err)
	}
	if err := h1.Close(); err != nil {
		t.Fatalf("第一次关句柄失败: %v", err)
	}
	if err := h1.Close(); err != nil {
		t.Fatalf("重复关同一句柄必须幂等返回 nil: %v", err)
	}
	if _, _, err := h2.LoadAllMeta(); err != nil {
		t.Fatalf("重复 Close 不得抢占另一句柄的引用（h2 读失败）: %v", err)
	}
	if err := h2.Apply(StateDelta{Threads: []Thread{
		{ID: "th_1", BranchID: "br_1", Kind: KindWorker, Title: "仍可写", Status: StatusPending},
	}}); err != nil {
		t.Fatalf("重复 Close 不得抢占另一句柄的引用（h2 写失败）: %v", err)
	}
	if err := h2.Close(); err != nil {
		t.Fatalf("关 h2 失败: %v", err)
	}
	// 引用计数归零后库已关：重新打开应成功且读得到刚写的行。
	h3, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("引用归零后重开状态库失败: %v", err)
	}
	defer func() { _ = h3.Close() }()
	threads, _, err := h3.LoadAllMeta()
	if err != nil || len(threads) != 1 || threads[0].ID != "th_1" {
		t.Fatalf("重开应读到 h2 写入的行，实际 %+v err=%v", threads, err)
	}
}

// 单句柄重复 Close 幂等：第二次返回 nil 不 panic，之后仍能重新打开同一目录。
func TestStateStoreRepeatedCloseOnSingleHandleIsNoop(t *testing.T) {
	dir := t.TempDir()
	h, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("同一句柄重复 Close 应幂等返回 nil: %v", err)
	}
	h2, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("重复 Close 后重开失败: %v", err)
	}
	defer func() { _ = h2.Close() }()
	if _, _, err := h2.LoadAllMeta(); err != nil {
		t.Fatalf("重开后读失败: %v", err)
	}
}

// 旧句柄不得误关后来新开的同 key 库（共享表项已是新 db 时，旧句柄的 Close 必须什么都不做）。
func TestStateStoreStaleHandleDoesNotCloseReopenedDB(t *testing.T) {
	dir := t.TempDir()
	h1, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	if err := h1.Close(); err != nil {
		t.Fatalf("关 h1 失败: %v", err)
	}
	h3, err := OpenStateStore(dir)
	if err != nil {
		t.Fatalf("重开状态库失败: %v", err)
	}
	defer func() { _ = h3.Close() }()
	if err := h1.Close(); err != nil {
		t.Fatalf("旧句柄再 Close 应 no-op: %v", err)
	}
	if _, _, err := h3.LoadAllMeta(); err != nil {
		t.Fatalf("旧句柄不得误关后来新开的库（h3 读失败）: %v", err)
	}
}

// canonical key 必须解析符号链接：同一物理目录经软链打开要复用共享句柄。
// 修复前必失败依据：旧 key 只做 Clean(Abs)，软链与真实路径各得一个 key → 第二次绕过共享表
// 直接 bbolt.Open 同一个 tree.db → 撞自己独占的 flock 卡 5s 后返回「打开状态库失败: timeout」。
func TestStateStoreSymlinkDirSharesHandle(t *testing.T) {
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("当前环境不支持创建符号链接: %v", err)
	}
	h1, err := OpenStateStore(realDir)
	if err != nil {
		t.Fatalf("打开真实目录失败: %v", err)
	}
	h2, err := OpenStateStore(link)
	if err != nil {
		t.Fatalf("符号链接别名应与真实路径共享句柄（撞 flock 会卡 5s 超时）: %v", err)
	}
	// dir/../dir 形式（Clean 后同路径）同样是别名，必须落到同一 key。
	h3, err := OpenStateStore(realDir + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(realDir))
	if err != nil {
		t.Fatalf("dir/../dir 别名应与真实路径共享句柄: %v", err)
	}
	// 共享同一 db：h1 写入，h2/h3 立刻读到。
	if err := h1.Apply(StateDelta{Threads: []Thread{
		{ID: "th_1", BranchID: "br_1", Kind: KindWorker, Title: "共享", Status: StatusPending},
	}}); err != nil {
		t.Fatalf("经真实路径句柄写入失败: %v", err)
	}
	for _, h := range []*StateStore{h2, h3} {
		threads, _, err := h.LoadAllMeta()
		if err != nil || len(threads) != 1 || threads[0].ID != "th_1" {
			t.Fatalf("别名句柄应与真实路径共享同一个库，实际 %+v err=%v", threads, err)
		}
	}
	for _, h := range []*StateStore{h1, h2, h3} {
		if err := h.Close(); err != nil {
			t.Fatalf("关句柄失败: %v", err)
		}
	}
	h4, err := OpenStateStore(link)
	if err != nil {
		t.Fatalf("全部关闭后经软链重开失败: %v", err)
	}
	defer func() { _ = h4.Close() }()
	if _, _, err := h4.LoadAllMeta(); err != nil {
		t.Fatalf("重开后读失败: %v", err)
	}
}
