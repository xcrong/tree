// 设置页默认模型与通用区：默认配置加载/保存、LLM 判定续跑开关、主题三态。
// 从 Settings.tsx 机械搬出，保持请求链与脏基线行为不变。
import { useEffect, useState } from "react";
import { getDefaults, setDefaults, toErrorMessage } from "../api/client";
import { t } from "../i18n";
import { log } from "../log";
import { setValidEfforts } from "../thinking";
import type { DefaultsInfo, ThreadKind } from "../types";
import { applyTheme, loadTheme, saveTheme, type ThemeMode } from "../utils/theme";

function cloneDefaults(d: DefaultsInfo | null): DefaultsInfo | null {
  return d === null ? null : (JSON.parse(JSON.stringify(d)) as DefaultsInfo);
}

export function useDefaultsSettings({ online }: { online: boolean }) {
  const [defaults, setDefaultsState] = useState<DefaultsInfo | null>(null);
  // 默认模型脏基线：最近加载/保存成功的服务端值；DefaultsSection 据此 onDirtyChange 上报。
  const [defaultsBaseline, setDefaultsBaseline] = useState<DefaultsInfo | null>(null);
  const [defaultsDirty, setDefaultsDirty] = useState(false);
  const [defaultsError, setDefaultsError] = useState("");
  const [defaultsSaving, setDefaultsSaving] = useState(false);
  const [savedTick, setSavedTick] = useState(false);
  // 主题三态：打开弹窗读当前值，切换即 applyTheme 写 dataset + 落盘（与旧底栏同口径）。
  const [theme, setTheme] = useState<ThemeMode>(() => loadTheme());

  // 写盘走 utils/theme.saveTheme（appStorage 底座统一记日志），组件不直连 localStorage。
  const handleThemeChange = (mode: ThemeMode) => {
    setTheme(mode);
    applyTheme(mode);
    saveTheme(mode);
  };

  // 进设置页拉一次默认配置；只在 promise 回调里落状态，
  // 不在 effect 里同步 setState（set-state-in-effect），离线文案走返回值派生。
  useEffect(() => {
    if (!online) return;
    let alive = true;
    getDefaults()
      .then((d) => {
        if (!alive) return;
        setValidEfforts(d.validEfforts);
        setDefaultsState(d);
        setDefaultsBaseline(cloneDefaults(d));
        setDefaultsDirty(false);
        setDefaultsError("");
      })
      .catch((e) => {
        if (!alive) return;
        log.warn("settings.defaults_load_failed", "默认配置加载失败", e);
        setDefaultsError(toErrorMessage(e));
      });
    return () => {
      alive = false;
    };
  }, [online]);

  useEffect(() => {
    if (!savedTick) return;
    const t = window.setTimeout(() => setSavedTick(false), 1800);
    return () => window.clearTimeout(t);
  }, [savedTick]);

  const handleSaveDefaults = async () => {
    if (!defaults) return;
    if (!online) {
      setDefaultsError(t("后端不可达"));
      return;
    }
    setDefaultsSaving(true);
    setDefaultsError("");
    try {
      const saved = await setDefaults(defaults);
      setValidEfforts(saved.validEfforts);
      setDefaultsState(saved);
      setDefaultsBaseline(cloneDefaults(saved));
      setDefaultsDirty(false);
      setSavedTick(true);
    } catch (e) {
      log.warn("settings.defaults_save_failed", "默认配置保存失败", e);
      setDefaultsError(toErrorMessage(e));
    } finally {
      setDefaultsSaving(false);
    }
  };

  // 通用页单开关即点即存（走同一 PUT defaults 落盘，无需保存钮）；
  // 失败回滚勾选态并显错误，避免界面与盘上不一致。
  const toggleDefaultsField = async (
    field: "llmJudgeContinue" | "autoThinkingEffort" | "retryEnabled",
    next: boolean,
    logKey: string,
    logText: string,
  ) => {
    if (!defaults) return;
    if (!online) {
      setDefaultsError(t("后端不可达"));
      return;
    }
    const prev = defaults;
    setDefaultsSaving(true);
    setDefaultsError("");
    setDefaultsState({ ...defaults, [field]: next });
    try {
      const saved = await setDefaults({ ...defaults, [field]: next });
      setValidEfforts(saved.validEfforts);
      setDefaultsState(saved);
      setDefaultsBaseline(cloneDefaults(saved));
      setDefaultsDirty(false);
    } catch (e) {
      log.warn(logKey, logText, e);
      setDefaultsState(prev);
      setDefaultsError(toErrorMessage(e));
    } finally {
      setDefaultsSaving(false);
    }
  };

  const handleLLMJudgeToggle = (next: boolean) =>
    toggleDefaultsField("llmJudgeContinue", next, "settings.llm_judge_toggle_failed", "切换 LLM 判定续跑失败");
  const handleAutoThinkingEffortToggle = (next: boolean) =>
    toggleDefaultsField("autoThinkingEffort", next, "settings.auto_thinking_effort_toggle_failed", "切换自动思考强度失败");
  const handleRetryToggle = (next: boolean) =>
    toggleDefaultsField("retryEnabled", next, "settings.retry_toggle_failed", "切换自动重试失败");

  const setMasterDefault = (patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      return { ...base, master: { ...base.master, ...patch } };
    });

  const setKindDefault = (kind: ThreadKind, patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) =>
    setDefaultsState((d) => {
      const base: DefaultsInfo = d ?? { provider: "", kinds: {} };
      const prev = base.kinds?.[kind] ?? { provider: "", model: "" };
      return { ...base, kinds: { ...base.kinds, [kind]: { ...prev, ...patch } } };
    });

  // 供 Settings 组合层在确认放弃默认修改时回滚到基线。
  const discardDefaults = () => {
    setDefaultsState(cloneDefaults(defaultsBaseline));
    setDefaultsDirty(false);
  };

  return {
    defaults,
    defaultsBaseline,
    defaultsDirty,
    setDefaultsDirty,
    // 离线文案渲染期派生（不靠 effect 同步 setState），在线时才看接口错误。
    defaultsError: online ? defaultsError : t("后端不可达"),
    defaultsSaving,
    savedTick,
    theme,
    handleThemeChange,
    handleSaveDefaults,
    handleLLMJudgeToggle,
    handleAutoThinkingEffortToggle,
    handleRetryToggle,
    setMasterDefault,
    setKindDefault,
    discardDefaults,
  };
}
