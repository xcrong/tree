package providerctl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/providers"
)

// DeleteProvider 的每条错误返回都必须释放 Ctl.mu：漏解一次就永久持有，
// 之后 ListProviders/SwitchProvider/BuildProvider 全挂死（engine 每轮解析供应商会卡住）。
func TestDeleteCurrentProviderReleasesLock(t *testing.T) {
	c := testCtl(t)
	if err := c.DeleteProvider("a"); err == nil {
		t.Fatal("删 current 应被拒")
	}
	if !c.mu.TryLock() {
		t.Fatal("删 current 被拒后 Ctl.mu 未释放（锁泄漏）")
	}
	c.mu.Unlock()
	if got := c.ListProviders(); len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("锁释放后应仍可列出供应商: %+v", got)
	}
}

// 落盘失败回滚路径同样必须解锁，且 c.all 回滚成删除前状态。
func TestDeleteProviderSaveFailureReleasesLock(t *testing.T) {
	c := testCtl(t)
	c.all = append(c.all, providers.CustomProvider{
		ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
		Model: "m1", ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	})
	// cfgPath 指向一个普通文件之下，MkdirAll 失败 → saveLocked 报错。
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.cfgPath = filepath.Join(blocker, "config.toml")
	if err := c.DeleteProvider("b"); err == nil {
		t.Fatal("落盘失败应报错")
	}
	if !c.mu.TryLock() {
		t.Fatal("落盘失败回滚后 Ctl.mu 未释放（锁泄漏）")
	}
	c.mu.Unlock()
	if len(c.all) != 2 {
		t.Fatalf("落盘失败应回滚 c.all，实际 %d 个", len(c.all))
	}
}
