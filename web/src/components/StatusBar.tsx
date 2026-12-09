// 底瘦状态栏：provider Choice + model 文本 + usage/状态。
// 模型切换只做展示层选择，真正切换等后端 /api 契约补齐（见 README 未验证项）。

export interface StatusInfo {
  provider: string;
  model: string;
  usage: string;
  backend: string;
}

const PROVIDERS = ["internal-mock", "openai-chat", "openai-responses", "anthropic"];

export default function StatusBar({
  status,
  onChange,
}: {
  status: StatusInfo;
  onChange: (s: StatusInfo) => void;
}) {
  return (
    <footer className="statusbar">
      <label className="status-item">
        provider
        <select
          value={status.provider}
          onChange={(e) => onChange({ ...status, provider: e.target.value })}
        >
          {PROVIDERS.map((p) => (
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
    </footer>
  );
}
