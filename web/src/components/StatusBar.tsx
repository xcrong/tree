// 底瘦状态栏：provider Choice + model 文本 + usage/状态。
// 模型切换只做展示层选择，真正切换等后端 /api 契约补齐（见 README 未验证项）。

export interface StatusInfo {
  provider: string;
  model: string;
  usage: string;
  backend: string;
}

// 后端 provider 候选为空时的静态兜底（离线空态下拉不空）。
// live 下以上游 /api/providers 为准，经 App.options 传入。
const FALLBACK_PROVIDERS = ["openai-chat", "openai-responses", "anthropic"];

export default function StatusBar({
  status,
  onChange,
  options,
}: {
  status: StatusInfo;
  onChange: (s: StatusInfo) => void;
  options?: string[];
}) {
  const list = options && options.length > 0 ? options : FALLBACK_PROVIDERS;
  return (
    <footer className="statusbar">
      <label className="status-item">
        provider
        <select
          value={status.provider}
          onChange={(e) => onChange({ ...status, provider: e.target.value })}
        >
          {list.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </select>
      </label>
      <label className="status-item">
        model
        <input
          value={status.model}
          onChange={(e) => onChange({ ...status, model: e.target.value })}
          placeholder="model id"
        />
      </label>
      <span className="status-item dim">{status.usage}</span>
      <span className="status-item dim">{status.backend}</span>
      <span className="status-item dim send-hint">当前块 Cmd/Ctrl+Enter 发送给 agent</span>
    </footer>
  );
}
