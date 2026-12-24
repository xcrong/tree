package providerctl

import (
	"errors"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/providers"
)

// 供应商重复/删空等状态冲突必须按哨兵 errors.Is(err, apicontract.ErrConflict) 判定，
// 使 HTTP 409 不依赖中文文案子串；原中文文案与 ErrProviderInUse 语义同时保留。
func TestCtlConflictErrorsWrapErrConflict(t *testing.T) {
	// 重复 ID 创建。
	c := testCtl(t)
	_, dupErr := c.CreateProvider(apicontract.ProviderWrite{
		ID: "a", Kind: strPtr("chat"), BaseURL: "http://y", APIKey: "k",
		ModelProfiles: profilesPtr(apicontract.ModelProfileDTO{ID: "m1"}),
	})
	if !errors.Is(dupErr, apicontract.ErrConflict) || !strings.Contains(dupErr.Error(), "已存在") {
		t.Fatalf("重复创建应包装 ErrConflict 且保留中文文案，实际 %v", dupErr)
	}

	cases := []struct {
		name   string
		setup  func() (*Ctl, string)
		phrase string
	}{
		{
			name: "删当前供应商",
			setup: func() (*Ctl, string) {
				return testCtl(t), "a"
			},
			phrase: "不可删",
		},
		{
			name: "删至空",
			setup: func() (*Ctl, string) {
				c := testCtl(t)
				c.current = "other" // 只留一个供应商且非 current
				return c, "a"
			},
			phrase: "至少保留一个供应商",
		},
		{
			name: "被全局默认引用",
			setup: func() (*Ctl, string) {
				c := testCtl(t)
				c.all = append(c.all, providers.CustomProvider{
					ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
					Model: "bm1", ModelProfiles: []providers.ModelProfile{{ID: "bm1"}},
				})
				c.current, c.defaultProvider, c.defaultModel = "b", "a", "m1"
				return c, "a"
			},
			phrase: "被全局默认引用",
		},
		{
			name: "被 master 默认引用",
			setup: func() (*Ctl, string) {
				c := testCtl(t)
				c.all = append(c.all, providers.CustomProvider{
					ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
					Model: "bm1", ModelProfiles: []providers.ModelProfile{{ID: "bm1"}},
				})
				c.current = "b"
				c.masterDefault = providers.ProviderRef{Provider: "a", Model: "m1"}
				return c, "a"
			},
			phrase: "被 defaults.master 引用",
		},
		{
			name: "被 kind 默认引用",
			setup: func() (*Ctl, string) {
				c := testCtl(t)
				c.all = append(c.all, providers.CustomProvider{
					ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
					Model: "bm1", ModelProfiles: []providers.ModelProfile{{ID: "bm1"}},
				})
				c.current = "b"
				c.kindDefaults = map[string]providers.ProviderRef{"writer": {Provider: "a", Model: "m1"}}
				return c, "a"
			},
			phrase: "被 defaults.kinds.writer 引用",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, id := tc.setup()
			err := c.DeleteProvider(id)
			if !errors.Is(err, apicontract.ErrConflict) {
				t.Fatalf("删除拒绝应包装 ErrConflict，实际 %v", err)
			}
			if !errors.Is(err, apicontract.ErrProviderInUse) {
				t.Fatalf("删除拒绝应继续兼容 ErrProviderInUse，实际 %v", err)
			}
			if !strings.Contains(err.Error(), tc.phrase) {
				t.Fatalf("中文文案应保留 %q，实际 %v", tc.phrase, err)
			}
		})
	}
}

// BuildProvider 的 PickModel 回落仅供 engine resolver 解析 Thread 绑定/历史模型名
// （模型可能已从档案删除，回落首张档案保旧线程可跑）：
// 空模型先回落当前运行时模型，不命中档案再回落首张档案；
// 用户可见配置入口（SwitchProvider/SetDefaults/ValidateKindDefaults）则严格报错，不回落。
func TestBuildProviderHistoricalFallbackOnly(t *testing.T) {
	c := testCtl(t) // "a" 档案 [m1, m2]，当前模型 m1
	// 历史模型名 m-old 已不在档案 → 仅供历史/绑定解析回落首张档案 m1。
	p, err := c.BuildProvider("a", "m-old")
	if err != nil {
		t.Fatalf("历史模型解析应回落首张档案而非报错: %v", err)
	}
	if got := p.ModelName(); got != "m1" {
		t.Fatalf("历史模型应回落 m1，实际 %q", got)
	}
	// 空模型先守当前运行时模型。
	c.model = "m2"
	p, err = c.BuildProvider("a", "")
	if err != nil || p.ModelName() != "m2" {
		t.Fatalf("空模型应守当前运行时模型 m2，实际 %q %v", modelNameOrEmpty(p), err)
	}
	// 配置入口严格拦截同一错配模型，不静默回落。
	if _, err := c.SwitchProvider("a", "m-old"); !errors.Is(err, apicontract.ErrModelNotInProfiles) {
		t.Fatalf("SwitchProvider 应拒绝档案外模型，实际 %v", err)
	}
	if _, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", Model: "m-old"}); err == nil {
		t.Fatal("SetDefaults 全局默认应拒绝档案外模型")
	}
	if err := providers.ValidateKindDefaults(map[string]providers.ProviderRef{
		"writer": {Provider: "a", Model: "m-old"},
	}, c.all); err == nil {
		t.Fatal("ValidateKindDefaults 应拒绝档案外模型")
	}
	// 未知供应商仍报错，不凭空造 provider。
	if _, err := c.BuildProvider("ghost", "m1"); err == nil {
		t.Fatal("未知供应商应报错")
	}
}

func modelNameOrEmpty(p providers.Provider) string {
	if p == nil {
		return ""
	}
	return p.ModelName()
}
