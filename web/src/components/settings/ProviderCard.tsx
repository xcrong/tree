import type { ProviderInfo, ProviderModelsResult } from "../../types";
import { detailMeta } from "./providerUtils";

// 单个供应商卡：头信息 + 模型标签墙（平铺可见）+ 拉取新增模型。
// 纯展示组件，状态由 Settings 持有。
export default function ProviderCard({
  p,
  fetched,
  loading,
  merr,
  busy,
  sel,
  armed,
  deletingId,
  onEdit,
  onFetchModels,
  onDelete,
  onArmCancel,
  onTogglePick,
  onWriteModels,
  onSwitchModel,
  currentSelection,
  switchDisabledReason,
  switchingKey,
}: {
  p: ProviderInfo;
  fetched?: ProviderModelsResult;
  loading: boolean;
  merr: string;
  busy: boolean;
  sel: string[];
  armed: boolean;
  deletingId: string | null;
  onEdit: (p: ProviderInfo) => void;
  onFetchModels: (p: ProviderInfo) => void;
  onDelete: (p: ProviderInfo) => void;
  onArmCancel: () => void;
  onTogglePick: (id: string, m: string) => void;
  onWriteModels: (p: ProviderInfo) => void;
  onSwitchModel: (p: ProviderInfo, model: string) => void;
  currentSelection?: { provider: string; model: string };
  switchDisabledReason?: string;
  switchingKey?: string | null;
}) {
  const profiles = p.modelProfiles ?? [];
  const detailOf = (m: string) => (fetched?.details ?? []).find((d) => d.model === m);
  const configured = new Set(profiles.map((pr) => pr.id));
  const newModels = (fetched?.models ?? []).filter((m) => !configured.has(m));

  return (
    <div className="set-card">
      <div className="set-card-head">
        <span className="set-id">{p.id}</span>
        {p.current && <span className="badge is-ok">当前供应商</span>}
        <span className="badge is-neutral">{p.kind ? `默认端点 ${p.kind}` : "端点逐模型"}</span>
        <span className="set-card-actions">
          <button className="btn is-ghost" onClick={() => onEdit(p)} title={`编辑 ${p.id}`}>
            编辑
          </button>
          <button
            className="btn is-ghost"
            onClick={() => onFetchModels(p)}
            disabled={loading}
            title={`从上游拉取 ${p.id} 的模型列表，只显示未配置的`}
          >
            {loading ? "拉取中…" : "拉取模型"}
          </button>
          {armed ? (
            <>
              <button
                className="btn is-danger armed"
                disabled={deletingId === p.id}
                onClick={() => onDelete(p)}
                title={`确认删除 ${p.id}`}
              >
                {deletingId === p.id ? "删除中…" : "确认删除？"}
              </button>
              <button className="btn is-ghost" disabled={deletingId === p.id} onClick={onArmCancel}>
                取消
              </button>
            </>
          ) : (
            <button
              className="btn is-danger"
              onClick={() => onDelete(p)}
              title={p.current ? `当前供应商 ${p.id} 不可删，请先切换` : `删除 ${p.id}`}
              disabled={p.current}
            >
              删除
            </button>
          )}
        </span>
      </div>
      <div className="set-meta set-mono">{p.baseUrl || "—"}</div>
      <div className="set-meta">密钥：{p.keySource || "—"}</div>

      {profiles.length > 0 ? (
        <div className="set-models-sec">
          <div className="set-meta">已配置模型（{profiles.length}）</div>
          <div className="set-model-tags">
            {profiles.map((pr) => {
              const isCur = currentSelection
                ? currentSelection.provider === p.id && currentSelection.model === pr.id
                : p.current && p.model === pr.id;
              const switching = switchingKey === `${p.id}\u001f${pr.id}`;
              return (
                <button
                  key={pr.id}
                  type="button"
                  className={`set-model-tag${isCur ? " is-current" : ""}`}
                  disabled={isCur || switchingKey !== null || !!switchDisabledReason}
                  onClick={() => onSwitchModel(p, pr.id)}
                  title={
                    switching
                      ? "切换中…"
                      : isCur
                        ? `正在使用 ${pr.id}`
                        : switchDisabledReason
                          ? switchDisabledReason
                          : `切到 ${p.id} / ${pr.id}（与底栏右下角相同）`
                  }
                >
                  {switching ? "切换中…" : pr.id}
                </button>
              );
            })}
          </div>
        </div>
      ) : (
        <div className="set-meta">暂无已配置模型，点「拉取模型」添加或点编辑手填</div>
      )}

      {merr !== "" && <div className="set-error">{merr}</div>}
      {fetched && (
        <div className="set-fetch">
          <div className="set-fetch-head">
            <span className={fetched.source === "upstream" ? "badge is-accent" : "badge is-neutral"}>
              {fetched.source === "upstream" ? "上游拉取" : "已配置"}
            </span>
            {fetched.error ? (
              <span className="set-meta">{fetched.error}</span>
            ) : newModels.length === 0 ? (
              <span className="set-meta">上游模型都已配置</span>
            ) : (
              <span className="set-meta">勾选未配置模型后写入</span>
            )}
          </div>
          {newModels.length > 0 && (
            <>
              <ul className="set-picklist">
                {newModels.map((m) => {
                  const d = detailOf(m);
                  const name = d?.displayName?.trim() ? d.displayName : m;
                  const meta = [
                    d && d.displayName?.trim() && d.displayName !== m ? m : "",
                    d ? detailMeta(d) : "",
                  ]
                    .filter((x) => x !== "")
                    .join(" · ");
                  return (
                    <li key={m} className="set-pickrow">
                      <input
                        type="checkbox"
                        checked={sel.includes(m)}
                        disabled={busy}
                        onChange={() => onTogglePick(p.id, m)}
                        title={`勾选 ${m}`}
                        aria-label={`勾选 ${m}`}
                      />
                      <span className="set-pickname" title={d?.displayName ? `${d.displayName}（${m}）` : m}>
                        {name}
                      </span>
                      {meta !== "" && (
                        <span
                          className="set-meta set-mono"
                          title={d?.nativeEndpoints?.length ? `${m} · 原生端点：${d.nativeEndpoints.join(", ")}` : m}
                        >
                          {meta}
                        </span>
                      )}
                    </li>
                  );
                })}
              </ul>
              <div className="set-row">
                <button
                  className="btn is-ghost"
                  disabled={busy}
                  onClick={() => onWriteModels(p)}
                  title={`把勾选的 ${sel.length} 个模型（带发现详情）写入 ${p.id}`}
                >
                  {busy ? "写入中…" : `加入已配置（已选 ${sel.length}）`}
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}
