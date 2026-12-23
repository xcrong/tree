package providerctl

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/providers"
)

// UpdateProvider 落盘失败时，c.model/c.defaultModel/c.defaultProvider 的回滚必须与
// c.all[idx] 同处临界区：旧写法把它们挪到 c.mu.Unlock() 之后，并发的
// ListProviders/SwitchProvider 会读到「列表已回滚、模型已改」的半截状态。
// 锁内回滚时本用例（配 -race 跑）不报竞争，且回滚值与落盘失败前一致。
func TestUpdateProviderRollbackUnderLock(t *testing.T) {
	c := testCtl(t)
	// cfgPath 落在普通文件之下：saveLocked 的 MkdirAll 失败 → 每次 Update 都走回滚分支。
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.cfgPath = filepath.Join(blocker, "config.toml")
	c.kindDefaults = map[string]providers.ProviderRef{}
	c.defaultProvider, c.defaultModel = "a", "m1"

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				// 只读并发方：全部经 c.mu 访问，锁外回滚才会被 -race 抓到。
				_ = c.ListProviders()
				_ = c.GetDefaults()
			}
		}
	}()
	for i := 0; i < 20; i++ {
		w := apicontract.ProviderWrite{
			ModelProfiles: profilesPtr(apicontract.ModelProfileDTO{ID: "m2"}),
		}
		if _, err := c.UpdateProvider("a", w); err == nil {
			close(stop)
			wg.Wait()
			t.Fatal("落盘应失败")
		}
	}
	close(stop)
	wg.Wait()

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.all) != 1 || len(c.all[0].ModelProfiles) != 2 || c.all[0].ModelProfiles[0].ID != "m1" {
		t.Fatalf("c.all 应回滚成改动前: %+v", c.all)
	}
	if c.model != "m1" || c.defaultModel != "m1" || c.defaultProvider != "a" {
		t.Fatalf("三字段应回滚成改动前: model=%q defaultModel=%q defaultProvider=%q", c.model, c.defaultModel, c.defaultProvider)
	}
}
