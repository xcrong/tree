// 底瘦状态栏：provider 选择器 + model 选择器 + usage/状态。
// 选项全部来自后端 GET /api/providers（id/model 去重），不编假数据；
// 离线时下拉仅占位（“—”），不提供可选手感。

import type { ProviderInfo } from "../types";

export interface StatusInfo {
  provider: string;
  model: string;
  usage: string;
  backend: string;
}

// 后端 provider 候选为空时的静态兜底（离线空态下拉不空）。
// live 下以上游 /api/providers 为准，经 App.providers 传入。
const FALLBACK_PROVIDERS = ["openai-chat", "openai-responses", "anthropic"];

export default function StatusBar({
  status,
  onChange,
  providers,
  onOpenSettings,
}: {
  status: StatusInfo;
  onChange: (s: StatusInfo) => void;
  providers?: ProviderInfo[];
  onOpenSettings?: () => void;
}) {
  const live = (providers ?? []).length > 0;
  const providerList = live ? (providers ?? []).map((p) => p.id) : FALLBACK_PROVIDERS;
  // model 选项：后端各 provider 的 model 去重；当前 model 不在列表里时补上
  //（刚做过 model 覆盖、列表还没刷新也能选中回显）。
  const seen = new Set<string>();
  const modelList: string[] = [];
  for (const p of providers ?? []) {
    if (p.model && !seen.has(p.model)) {
      seen.add(p.model);
      modelList.push(p.model);
    }
  }
  if (status.model && !seen.has(status.model)) modelList.push(status.model);

  return (
    <footer className="statusbar">
      <label className="status-item">
        provider
        <select
          value={status.provider}
          onChange={(e) => onChange({ ...status, provider: e.target.value })}
        >
          {!live && (
            <option key="" value="">
              —
            </option>
          )}
          {providerList.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </select>
      </label>
      <label className="status-item">
        model
        <select
          value={status.model}
          onChange={(e) => onChange({ ...status, model: e.target.value })}
          disabled={!live && modelList.length === 0}
        >
          {modelList.length === 0 && (
            <option key="" value="">
              —
            </option>
          )}
          {modelList.map((m) => (
            <option key={m} value={m}>
              {m}
            </option>
          ))}
        </select>
      </label>
      <span className="status-item dim">{status.usage}</span>
      <span className="status-item dim">{status.backend}</span>
      <span className="status-item dim send-hint">当前块 Cmd/Ctrl+Enter 发送给 agent</span>
      {onOpenSettings && (
        <button className="icon-btn" onClick={onOpenSettings} title="供应商配置与默认模型">
          ⚙ 设置
        </button>
      )}
    </footer>
  );
}
