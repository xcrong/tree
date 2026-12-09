package viva

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
)

// settingsFile* 与 internal/providers.config.go 同形，另加 max_running_subs/max_iters。
// internal 只读，读写全放 ui/viva；Key 明文永不进日志/快照。
type settingsFileProvider struct {
	Kind       string `toml:"kind"`
	BaseURL    string `toml:"base_url"`
	Model      string `toml:"model"`
	APIKey     string `toml:"api_key"`
	APIKeyEnv  string `toml:"api_key_env"`
	APIKeyFile string `toml:"api_key_file"`
}

type settingsFileDefaults struct {
	Provider      string `toml:"provider"`
	MaxRunningSub int    `toml:"max_running_subs"`
	MaxIters      int    `toml:"max_iters"`
}

type settingsFileConfig struct {
	Providers map[string]settingsFileProvider `toml:"providers"`
	Defaults  settingsFileDefaults            `toml:"defaults"`
}

// keySourceLabel 脱敏展示 Key 来源，不含明文。
func keySourceLabel(cp providers.CustomProvider) string {
	switch {
	case cp.APIKey != "":
		return "api_key"
	case cp.APIKeyFile != "":
		return "api_key_file:" + cp.APIKeyFile
	case cp.APIKeyEnv != "":
		return "api_key_env:" + cp.APIKeyEnv
	default:
		return "none"
	}
}

// MaskedProviders 返回脱敏副本（APIKey 明文已清），展示用。
func (m *Model) MaskedProviders() []providers.CustomProvider {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]providers.CustomProvider, 0, len(m.allProviders))
	for _, cp := range m.allProviders {
		cp.APIKey = ""
		out = append(out, cp)
	}
	return out
}

// SaveConfigFile 写 TOML（0600，目录 0700），供设置页与单测 round-trip 用。
// maxSubs<=0 回落 4（MaxRunningSubs 逻辑不动）；maxIters<=0 回落 engine.DefaultMaxIters。
func SaveConfigFile(path string, provs []providers.CustomProvider, def string, maxSubs, maxIters int) error {
	if len(provs) == 0 {
		return fmt.Errorf("供应商为空，至少保留一个")
	}
	if maxSubs < 1 {
		maxSubs = 4
	}
	maxIters = engine.NormalizeMaxIters(maxIters)
	fc := settingsFileConfig{
		Providers: map[string]settingsFileProvider{},
		Defaults:  settingsFileDefaults{Provider: def, MaxRunningSub: maxSubs, MaxIters: maxIters},
	}
	for _, cp := range provs {
		if err := cp.Validate(); err != nil {
			return err
		}
		fc.Providers[cp.ID] = settingsFileProvider{
			Kind: string(cp.Kind), BaseURL: cp.BaseURL, Model: cp.Model,
			APIKey: cp.APIKey, APIKeyEnv: cp.APIKeyEnv, APIKeyFile: cp.APIKeyFile,
		}
	}
	raw, err := toml.Marshal(fc)
	if err != nil {
		return fmt.Errorf("TOML 编码失败: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("建配置目录失败: %w", err)
		}
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("写配置失败: %w", err)
	}
	return nil
}

// LoadSettingsFile 读 TOML（含 max_running_subs/max_iters），返回全量+默认+并发上限+迭代上限。
// 缺省或 0 回落：maxSubs→4，maxIters→engine.DefaultMaxIters（兼容老配置文件）。
func LoadSettingsFile(path string) ([]providers.CustomProvider, string, int, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", 0, 0, fmt.Errorf("读配置失败: %w", err)
	}
	var fc settingsFileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return nil, "", 0, 0, fmt.Errorf("解析 TOML 失败: %w", err)
	}
	var out []providers.CustomProvider
	for id, fp := range fc.Providers {
		cp := providers.CustomProvider{
			ID: id, Kind: providers.ProviderKind(fp.Kind), BaseURL: fp.BaseURL, Model: fp.Model,
			APIKey: fp.APIKey, APIKeyEnv: fp.APIKeyEnv, APIKeyFile: fp.APIKeyFile,
		}
		if err := cp.Validate(); err != nil {
			return nil, "", 0, 0, fmt.Errorf("供应商 %s 非法: %w", id, err)
		}
		out = append(out, cp)
	}
	maxSubs := fc.Defaults.MaxRunningSub
	if maxSubs == 0 {
		maxSubs = 4
	}
	maxIters := engine.NormalizeMaxIters(fc.Defaults.MaxIters)
	return out, fc.Defaults.Provider, maxSubs, maxIters, nil
}

// settingToastByModel 给每个 Model 一个 Toaster：model.go 禁动，
// state 放包级映射（同包方法访问），Key 明文永不进这里，只有成功/失败文案。
var (
	settingToastMu      sync.Mutex
	settingToastByModel = map[*Model]*ui.Toaster{}
)

// toaster 取本窗的 Toaster（page 尾 Toasts 统一绘制）。
func (m *Model) toaster() *ui.Toaster {
	settingToastMu.Lock()
	defer settingToastMu.Unlock()
	t, ok := settingToastByModel[m]
	if !ok {
		t = &ui.Toaster{}
		settingToastByModel[m] = t
	}
	return t
}

// settings 画设置页：供应商列表 + 新增/删 + 默认值 + 保存。
// Section 风格卡片 + Divider 分隔（照抄 recipes：Section 是卡片，行间自己插 Divider）。
func (m *Model) settings(c ui.C) {
	ui.Scroll(c).Grow(1).Gap(spaceGap).Children(func() {
		ui.Column(c).Gap(spaceGap).Pad(12).FillWidth().Children(func() {
			ui.Text(c, "设置").FontSize(fontTitle).Bold()
			m.providersSection(c)
			ui.Divider(c)
			m.newProviderSection(c)
			ui.Divider(c)
			m.defaultsSection(c)
			ui.Divider(c)
			m.saveSection(c)
		})
	})
	ui.Toasts(c, m.toaster())
}

func (m *Model) providersSection(c ui.C) {
	theme := c.Theme()
	ui.Text(c, "供应商").FontSize(fontTitle).Bold()
	list := m.MaskedProviders()
	if len(list) == 0 {
		ui.Text(c, "无供应商，请新增").FontSize(fontAux).Muted()
		return
	}
	for i := range list {
		cp := list[i]
		i := i
		id := cp.ID
		ui.Column(c).FillWidth().Radius(radiusMsg).
			Background(theme.Card).Border(1, theme.Border).Pad(spaceGap).PadX(12).Gap(4).Children(func() {
			ui.Row(c.KeyInt(i)).Gap(spaceGap).Items(ui.Center).Children(func() {
				ui.Text(c, cp.ID).FontSize(fontBody).Bold()
				ui.Text(c, string(cp.Kind)).FontSize(fontAux).Muted()
				// 删除是危险操作：Destructive；新增/展开类用 Secondary；保存/发送保持 Primary。
				if ui.Button(c.Key("prov-del-"+id), "删除").Destructive().Clicked() {
					m.deleteProvider(id)
				}
			})
			ui.Text(c, cp.BaseURL).FontSize(fontAux).Muted()
			ui.Text(c, "model "+cp.Model+" · key "+keySourceLabel(cp)).FontSize(fontAux).Muted()
		})
	}
}

func (m *Model) newProviderSection(c ui.C) {
	ui.Text(c, "新增供应商").FontSize(fontTitle).Bold()
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "ID").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newID, "ID", "如 local").Grow(1)
		ui.Text(c, "种类").FontSize(fontAux).Muted()
		ui.Choice(c, &m.newKind, []string{"chat", "responses", "anthropic"}, func(s string) string { return s })
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "URL").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newBaseURL, "BaseURL", "http://127.0.0.1:9999").Grow(1)
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "模型").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newModel, "Model", "模型名").Grow(1)
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "env").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newKeyEnv, "KeyEnv", "API_KEY_ENV").Grow(1)
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "file").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newKeyFile, "KeyFile", "/path/to/key").Grow(1)
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "明文").FontSize(fontAux).Muted()
		ui.TextField(c, &m.newKeyPlain, "Key", "明文 Key（可选，不回显）").Secure().Grow(1)
		if ui.Button(c, "新增").Secondary().Clicked() {
			m.addProviderFromDraft()
		}
	})
	ui.Text(c, "Key 三选一：明文 > 文件 > 环境变量；明文不回显不落日志，保存后清空").FontSize(fontAux).Muted()
}

func (m *Model) defaultsSection(c ui.C) {
	ui.Text(c, "默认值").FontSize(fontTitle).Bold()
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Text(c, "默认供应商").FontSize(fontAux).Muted()
		ids := m.ProviderIDs()
		if len(ids) == 0 {
			ui.Text(c, "无").FontSize(fontAux).Muted()
		} else {
			m.mu.Lock()
			if m.settingsDefault == "" {
				m.settingsDefault = ids[0]
			}
			m.mu.Unlock()
			ui.Choice(c, &m.settingsDefault, ids, func(s string) string { return s })
		}
		ui.Text(c, "max_running_subs").FontSize(fontAux).Muted()
		ui.TextField(c, &m.settingsMaxSubs, "MaxSubs", "4").Grow(1)
		ui.Text(c, "max_iters").FontSize(fontAux).Muted()
		ui.TextField(c, &m.settingsMaxIters, "MaxIters", "32").Grow(1)
	})
}

func (m *Model) saveSection(c ui.C) {
	theme := c.Theme()
	m.mu.Lock()
	st := m.settingsStatus
	m.mu.Unlock()
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		// 保存是主操作：保持 Primary 默认蓝（新建/展开用 Secondary，删除用 Destructive）。
		if ui.Button(c, "保存配置").Clicked() {
			m.saveSettings()
		}
		if st != "" {
			if strings.HasPrefix(st, "失败") || strings.HasPrefix(st, "保存失败") {
				ui.Text(c, st).FontSize(fontAux).Color(theme.Danger)
			} else {
				ui.Text(c, st).FontSize(fontAux).Muted()
			}
		}
	})
}

// deleteProvider 删供应商并即时持久化（0600），热重载。
func (m *Model) deleteProvider(id string) {
	m.mu.Lock()
	keep := m.allProviders[:0]
	for _, cp := range m.allProviders {
		if cp.ID != id {
			keep = append(keep, cp)
		}
	}
	kept := append([]providers.CustomProvider(nil), keep...)
	m.allProviders = kept
	m.providerIDs = orderedProviderIDs(kept)
	if m.currentProvider == id {
		if len(m.providerIDs) > 0 {
			m.currentProvider = m.providerIDs[0]
			if cp, err := providers.Find(kept, m.currentProvider); err == nil {
				m.currentModel = cp.Model
			}
		} else {
			m.currentProvider = ""
			m.currentModel = ""
		}
		m.appliedProvider = m.currentProvider
		m.appliedModel = m.currentModel
	}
	if m.settingsDefault == id {
		if len(m.providerIDs) > 0 {
			m.settingsDefault = m.providerIDs[0]
		} else {
			m.settingsDefault = ""
		}
	}
	m.mu.Unlock()
	m.persistSettings("删除供应商 " + id)
}

// addProviderFromDraft 校验新增表单并即时持久化；明文用后即清。
func (m *Model) addProviderFromDraft() {
	m.mu.Lock()
	id := strings.TrimSpace(m.newID)
	kind := strings.TrimSpace(m.newKind)
	baseURL := strings.TrimSpace(m.newBaseURL)
	model := strings.TrimSpace(m.newModel)
	keyEnv := strings.TrimSpace(m.newKeyEnv)
	keyFile := strings.TrimSpace(m.newKeyFile)
	plain := m.newKeyPlain
	m.mu.Unlock()
	if kind == "" {
		kind = string(providers.KindResponses)
	}
	cp := providers.CustomProvider{
		ID: id, Kind: providers.ProviderKind(kind),
		BaseURL: baseURL, Model: model,
		APIKey: plain, APIKeyEnv: keyEnv, APIKeyFile: keyFile,
	}
	if err := cp.Validate(); err != nil {
		m.setSettingsStatus("失败：" + err.Error())
		return
	}
	m.mu.Lock()
	for _, e := range m.allProviders {
		if e.ID == id {
			m.mu.Unlock()
			m.setSettingsStatus("失败：ID 已存在 " + id)
			return
		}
	}
	m.allProviders = append(m.allProviders, cp)
	m.providerIDs = orderedProviderIDs(m.allProviders)
	// 表单清空，明文即 wipe。
	m.newID, m.newBaseURL, m.newModel = "", "", ""
	m.newKeyEnv, m.newKeyFile, m.newKeyPlain = "", "", ""
	m.mu.Unlock()
	m.persistSettings("新增供应商 " + id)
}

func (m *Model) setSettingsStatus(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settingsStatus = s
}

// saveSettings 手动保存按钮：解析 max_running_subs/max_iters 后持久化。
func (m *Model) saveSettings() {
	m.mu.Lock()
	maxSubs, err := strconv.Atoi(strings.TrimSpace(m.settingsMaxSubs))
	maxIters, ierr := strconv.Atoi(strings.TrimSpace(m.settingsMaxIters))
	m.mu.Unlock()
	if err != nil || maxSubs < 1 {
		m.setSettingsStatus("失败：max_running_subs 须为正整数")
		return
	}
	if ierr != nil || maxIters < 1 {
		m.setSettingsStatus("失败：max_iters 须为正整数")
		return
	}
	m.persistSettings("已保存")
}

// persistSettings 写盘（0600）+ 热重载 providers + Redacted 日志。
// Key 明文永不进日志：只记 Redacted 与长度。
// max_iters 同步写盘并即时应用到 Engine（若实现 SetMaxIters）。
func (m *Model) persistSettings(why string) {
	m.mu.Lock()
	provs := append([]providers.CustomProvider(nil), m.allProviders...)
	def := m.settingsDefault
	maxSubs, _ := strconv.Atoi(strings.TrimSpace(m.settingsMaxSubs))
	if maxSubs < 1 {
		maxSubs = 4
	}
	maxIters, _ := strconv.Atoi(strings.TrimSpace(m.settingsMaxIters))
	maxIters = engine.NormalizeMaxIters(maxIters)
	m.mu.Unlock()
	path, err := providers.DefaultConfigPath()
	if err != nil {
		m.setSettingsStatus("保存失败：取配置路径失败")
		return
	}
	if err := SaveConfigFile(path, provs, def, maxSubs, maxIters); err != nil {
		m.setSettingsStatus("保存失败：" + logging.ErrText(err, 200))
		return
	}
	// 热重载：重读文件为准，更新内存 + 重建当前 provider 引用（不断泵）。
	loaded, loadedDef, loadedMax, loadedIters, lerr := LoadSettingsFile(path)
	if lerr != nil {
		m.setSettingsStatus("保存失败：回读失败")
		return
	}
	m.mu.Lock()
	m.allProviders = loaded
	m.providerIDs = orderedProviderIDs(loaded)
	if m.settingsDefault == "" {
		m.settingsDefault = loadedDef
	}
	m.settingsMaxSubs = strconv.Itoa(loadedMax)
	m.settingsMaxIters = strconv.Itoa(loadedIters)
	m.settingsStatus = why + "，已保存"
	sw := m.switcher
	cur := m.currentProvider
	eng := m.engine
	m.mu.Unlock()
	if s, ok := eng.(interface{ SetMaxIters(int) }); ok {
		s.SetMaxIters(loadedIters)
	}
	m.toaster().Show("配置已保存", why, ui.ToastSuccess)
	// 重建当前引用，保证保存后即生效。
	if cp, ferr := providers.Find(loaded, cur); ferr == nil {
		if built, berr := cp.Build(nil); berr == nil && sw != nil {
			sw.Swap(built, cp.ID, cp.Model)
		}
		slog.Info("设置已保存热重载", "reason", why, "config", path, "default", loadedDef, "count", len(loaded), "maxRunningSubs", loadedMax, "maxIters", loadedIters)
		for _, p := range loaded {
			slog.Info("供应商", "info", p.Redacted())
		}
	} else if len(loaded) > 0 {
		// 旧 current 已不在：切到首个供应商，失败不吞错（toast+状态可见）。
		if serr := m.SwitchProvider(loaded[0].ID); serr != nil {
			m.setSettingsStatus("保存失败：切换供应商失败：" + serr.Error())
			m.toaster().Show("切换失败", serr.Error(), ui.ToastError)
			slog.Warn("保存后切换供应商失败", "id", loaded[0].ID, "err", serr)
		} else {
			slog.Info("设置已保存热重载", "reason", why, "config", path, "count", len(loaded))
			for _, p := range loaded {
				slog.Info("供应商", "info", p.Redacted())
			}
		}
	}
}

// SyncMaxItersDisplay 把启动时读到的 max_iters 同步到设置页展示。
// 只碰 max_iters 展示，不动 max_running_subs 逻辑。
func (m *Model) SyncMaxItersDisplay(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settingsMaxIters = strconv.Itoa(engine.NormalizeMaxIters(n))
}
