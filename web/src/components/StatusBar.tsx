// 统一底栏：全宽沉底，左状态右配置（VSCode 式）。
// 左侧=当前上下文（后端状态圆点 + 模型组合选择 + usage），右侧=全局配置（主题图标 + 设置齿轮）。
// 空闲 connected 不占文案只留圆点；running/失败/离线等才显示文字，避免文案跳动。
// 选项全部来自后端 GET /api/providers（每个供应商 × 其有效模型列表，去重合并 model 置首位；
// 无模型数据的供应商仅一项“id / （默认）”），文案格式 `provider / model`；
// 当前生效项沿用后端 current 口径（provider 对且 model 对），由 App 传入的 status 回显；
// 离线时下拉仅占位（“—”），不提供可选手感。
// 主题（浅色/深色/跟随系统）：localStorage key tree.theme 持久化，
// document.documentElement.dataset.theme 切换，无值=跟随系统（tokens 的
// prefers-color-scheme 回落块接管，无需 JS 监听）；main.tsx 首屏先调 initTheme 防闪。

import { useEffect, useState, type ChangeEvent } from "react";
import type { ProviderInfo } from "../types";

export type ThemeMode = "light" | "dark" | "system";

export const THEME_KEY = "tree.theme";

export function loadTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(THEME_KEY);
    return raw === "light" || raw === "dark" ? raw : "system";
  } catch {
    return "system";
  }
}

export function applyTheme(mode: ThemeMode): void {
  const root = document.documentElement;
  if (mode === "light") root.dataset.theme = "light";
  else if (mode === "dark") root.dataset.theme = "dark";
  else delete root.dataset.theme;
}

/** 首屏调用：读缓存即设 dataset，抢在首帧渲染前，避免浅/深闪烁。 */
export function initTheme(): void {
  try {
    applyTheme(loadTheme());
  } catch {
    // localStorage 不可用时保持跟随系统
  }
}

export interface StatusInfo {
  provider: string;
  model: string;
  usage: string;
  backend: string;
}

// 组合项 value 编码分隔符（U+001F，providerId 与 model 均不可能包含该字符）。
const SEP = "\u001f";

interface Combo {
  providerId: string;
  // null=默认项（选中后不传 model，守后端配置值）；非空=具体模型。
  model: string | null;
  label: string;
  value: string;
}

// 有效模型列表：model 与 models[] 去重合并，model 置首位，空串过滤。
function effectiveModels(p: ProviderInfo): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (m?: string) => {
    if (m && !seen.has(m)) {
      seen.add(m);
      out.push(m);
    }
  };
  push(p.model);
  for (const m of p.models ?? []) push(m);
  return out;
}

export default function StatusBar({
  status,
  onChange,
  providers,
  onOpenSettings,
}: {
  status: StatusInfo;
  onChange: (s: StatusInfo) => void;
  providers?: ProviderInfo[];
  onOpenSettings: () => void;
}) {
  const live = (providers ?? []).length > 0;

  // 组合项：每个供应商 × 其有效模型列表；无模型数据仅一项默认。
  const combos: Combo[] = [];
  for (const p of providers ?? []) {
    const eff = effectiveModels(p);
    if (eff.length === 0) {
      combos.push({
        providerId: p.id,
        model: null,
        label: `${p.id} / （默认）`,
        value: `${p.id}${SEP}`,
      });
    } else {
      for (const m of eff) {
        combos.push({
          providerId: p.id,
          model: m,
          label: `${p.id} / ${m}`,
          value: `${p.id}${SEP}${m}`,
        });
      }
    }
  }
  // 回显兜底：status 指向的组合不在列表里时（如后端新增/旧快照），补一项保证下拉不丢回显。
  if (
    status.provider &&
    !combos.some((c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""))
  ) {
    const m = status.model ?? "";
    combos.push({
      providerId: status.provider,
      model: m || null,
      label: m ? `${status.provider} / ${m}` : `${status.provider} / （默认）`,
      value: `${status.provider}${SEP}${m}`,
    });
  }

  const hit = combos.find(
    (c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""),
  );
  const selectedValue = hit ? hit.value : "";

  const handleSelect = (e: ChangeEvent<HTMLSelectElement>) => {
    const raw = e.target.value;
    if (!raw) return;
    const idx = raw.indexOf(SEP);
    const providerId = idx >= 0 ? raw.slice(0, idx) : raw;
    const model = idx >= 0 ? raw.slice(idx + SEP.length) : "";
    // 默认项 model 为空串：App 侧视为空守后端值，不传 model。
    onChange({ ...status, provider: providerId, model });
  };

  // 统一底栏：空闲 connected 不占文案，只留圆点；running/失败/离线等才显示文字。
  // connected 空闲=绿，running/tool/重试=蓝，后端不可达/失败=红，离线=灰。
  const backendText = status.backend || "—";
  const isIdle = backendText === "connected（/api）";
  const dotCls = !live
    ? "off"
    : /不可达|失败|failed|cancelled/i.test(backendText)
      ? "err"
      : /running|tool:|重试|attempt/i.test(backendText)
        ? "busy"
        : "ok";

  // 主题三态图标：单图标点击循环 light → dark → system，持久化 + 即时设 dataset。
  const [theme, setTheme] = useState<ThemeMode>(loadTheme);
  useEffect(() => {
    applyTheme(theme);
    try {
      localStorage.setItem(THEME_KEY, theme);
    } catch {
      // 持久化失败不影响本次切换
    }
  }, [theme]);

  const themeMeta =
    theme === "light" ? { label: "浅色" } : theme === "dark" ? { label: "深色" } : { label: "跟随系统" };
  const cycleTheme = () => {
    setTheme((t) => (t === "light" ? "dark" : t === "dark" ? "system" : "light"));
  };

  const themeIcon =
    theme === "light" ? (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
        <circle cx="12" cy="12" r="4" />
        <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
      </svg>
    ) : theme === "dark" ? (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
      </svg>
    ) : (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="2" y="3" width="20" height="14" rx="2" />
        <line x1="8" y1="21" x2="16" y2="21" />
        <line x1="12" y1="17" x2="12" y2="21" />
      </svg>
    );

  return (
    <footer className="statusbar">
      <div className="status-left">
        <span className="status-item" title={isIdle ? "后端空闲" : `后端：${backendText}`}>
          <span className={`status-dot ${dotCls}`} />
          {!isIdle && <span className="status-item dim">{backendText}</span>}
        </span>
        <label className="status-item" title="供应商 / 模型">
          <select value={selectedValue} onChange={handleSelect} disabled={!live}>
            {(!live || selectedValue === "") && (
              <option key="" value="">
                —
              </option>
            )}
            {combos.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
        </label>
        <span className="status-item dim" title="输入 / 输出 token 用量">{status.usage}</span>
      </div>
      <div className="status-right">
        <button
          className="icon-btn status-icon-btn"
          onClick={cycleTheme}
          title={`主题：${themeMeta.label}（点击切换）`}
          aria-label={`主题：${themeMeta.label}，点击切换`}
        >
          {themeIcon}
        </button>
        <button className="icon-btn status-icon-btn" onClick={onOpenSettings} title="供应商配置与默认模型" aria-label="设置">
          <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="3" />
            <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 0 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
          </svg>
        </button>
      </div>
    </footer>
  );
}
