import type { ProviderInfo, ProviderModelsResult } from "../../types";

// 单个供应商卡：展示 + 编辑/拉取/删除入口 + 拉取结果的勾选/设默认/写入档案。
// 纯展示组件，状态全由 Settings 持有，这里只收 props，不自建 fetch。
export default function ProviderCard({
  p,
  index,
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
  onPickDefault,
  onWriteModels,
}: {
  p: ProviderInfo;
  index: number;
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
  onPickDefault: (p: ProviderInfo, m: string) => void;
  onWriteModels: (p: ProviderInfo) => void;
}) {
  const profiles = p.modelProfiles ?? [];
  const detailOf = (m: string) => (fetched?.details ?? []).find((d) => d.model === m);
  return (
    <div className="set-card" key={p.id}>
      <div className="set-card-head">
        <span className="set-id">{p.id}</span>
        {p.current && <span className="set-badge-ok">current</span>}
        <span className="set-kind">{p.kind || "—"}</span>
      </div>
      <div className="set-meta set-mono">{p.baseUrl || "—"}</div>
      <div className="set-meta">key：{p.keySource || "—"}</div>
      <div className="set-meta">默认模型：{p.defaultModel || "—"}</div>
      {profiles.length > 0 ? (
        <details className="set-models" open={false}>
          <summary className="set-models-sum">档案（{profiles.length}）</summary>
          <div className="set-models-text set-mono">
            {profiles.map((pr) => {
              const bits: string[] = [pr.id];
              if (pr.contextTokens) bits.push(`ctx ${pr.contextTokens}`);
              if (pr.maxOutputTokens) bits.push(`out ${pr.maxOutputTokens}`);
              if (pr.thinkingOptions && pr.thinkingOptions.length > 0)
                bits.push(`档位 ${pr.thinkingOptions.join("/")}`);
              const flags: string[] = [];
              if (pr.parallelToolCalls === true) flags.push("并行开");
              if (pr.parallelToolCalls === false) flags.push("并行关");
              if (pr.systemPromptUpdates === true) flags.push("sysUpd开");
              if (pr.systemPromptUpdates === false) flags.push("sysUpd关");
              if (flags.length > 0) bits.push(flags.join(" "));
              return <div key={pr.id}>{bits.join(" · ")}</div>;
            })}
          </div>
        </details>
      ) : (
        <div className="set-meta">档案：—（至少 1 个，后端 400 前前端先拦）</div>
      )}
      <div className="set-actions">
        <div className="set-actions-main">
          <button className="btn-ghost" onClick={() => onEdit(p)} title={`编辑 ${p.id}`}>
            编辑
          </button>
          <button
            className="btn-ghost"
            onClick={() => onFetchModels(p)}
            disabled={loading}
            title={`拉取 ${p.id} 的模型列表`}
          >
            {loading ? "拉取中…" : "拉取模型"}
          </button>
        </div>
        <div className="set-actions-danger">
          {armed ? (
            <>
              <button
                className="btn-danger armed"
                disabled={deletingId === p.id}
                onClick={() => onDelete(p)}
                title={`确认删除 ${p.id}`}
              >
                {deletingId === p.id ? "删除中…" : "确认删除？"}
              </button>
              <button className="btn-ghost" disabled={deletingId === p.id} onClick={onArmCancel}>
                取消
              </button>
            </>
          ) : (
            <button
              className="btn-danger"
              onClick={() => onDelete(p)}
              title={p.current ? `当前供应商 ${p.id} 不可删，请先切换` : `删除 ${p.id}`}
              disabled={p.current}
            >
              删除
            </button>
          )}
        </div>
      </div>
      {merr !== "" && <div className="set-error">{merr}</div>}
      {fetched && (
        <div className="set-fetch">
          <div className="set-fetch-head">
            <span className={fetched.source === "upstream" ? "set-badge-up" : "set-badge-cfg"}>
              {fetched.source}
            </span>
            {fetched.error ? (
              <span className="set-meta">{fetched.error}</span>
            ) : (
              <span className="set-meta">点行名设为默认模型，勾选后写入档案</span>
            )}
          </div>
          {fetched.models.length === 0 ? (
            <div className="set-meta">（空）</div>
          ) : (
            <ul className="set-picklist">
              {fetched.models.map((m) => {
                const d = detailOf(m);
                const levels = d?.reasoningLevels ?? [];
                return (
                  <li key={m} className={"set-pickrow" + (p.defaultModel === m ? " is-default" : "")}>
                    <input
                      type="checkbox"
                      checked={sel.includes(m)}
                      disabled={busy}
                      onChange={() => onTogglePick(p.id, m)}
                      title={`勾选 ${m}，写入档案用`}
                      aria-label={`勾选 ${m}`}
                    />
                    <button
                      className="set-pickname"
                      disabled={busy}
                      onClick={() => onPickDefault(p, m)}
                      title={`设为 ${p.id} 的默认模型`}
                    >
                      {m}
                    </button>
                    {(levels.length > 0 || d?.contextTokens || d?.maxOutputTokens) && (
                      <span className="set-meta set-mono" title={m}>
                        {[
                          levels.length > 0 ? levels.join("/") : "",
                          d?.contextTokens ? `ctx ${d.contextTokens}` : "",
                          d?.maxOutputTokens ? `out ${d.maxOutputTokens}` : "",
                        ]
                          .filter((x) => x !== "")
                          .join(" · ")}
                      </span>
                    )}
                    {p.defaultModel === m && <span className="set-badge-ok">默认</span>}
                  </li>
                );
              })}
            </ul>
          )}
          {fetched.models.length > 0 && (
            <div className="set-row">
              <button
                className="btn-ghost"
                disabled={busy}
                onClick={() => onWriteModels(p)}
                title={`将勾选的 ${sel.length} 个模型发现详情写入 ${p.id} 的档案（已存在不覆盖）`}
              >
                {busy ? "写入中…" : `写入档案（已选 ${sel.length}）`}
              </button>
            </div>
          )}
          <datalist id={`prov-models-${index}`}>
            {[...new Set([...profiles.map((x) => x.id), ...fetched.models])].map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </div>
      )}
    </div>
  );
}
