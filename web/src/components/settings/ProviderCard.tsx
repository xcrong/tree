import type { ProviderInfo, ProviderModelsResult } from "../../types";
import { detailMeta } from "./providerUtils";

// 单个供应商卡：头信息 + 模型标签墙（平铺可见）+ 拉取模型（以上游覆盖本地档案）。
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
  onSyncModels,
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
  onSyncModels: (p: ProviderInfo) => void;
  onSwitchModel: (p: ProviderInfo, model: string) => void;
  currentSelection?: { provider: string; model: string };
  switchDisabledReason?: string;
  switchingKey?: string | null;
}) {
  const profiles = p.modelProfiles ?? [];
  const detailOf = (m: string) => (fetched?.details ?? []).find((d) => d.model === m);
  const configured = new Set(profiles.map((pr) => pr.id));
  // 只有上游成功返回才算「权威列表」：source=configured 是兜底回显，不能拿来覆盖。
  const upstream = fetched?.source === "upstream" ? fetched.models : [];
  const upstreamSet = new Set(upstream);
  const selSet = new Set(sel);
  const pickedCount = upstream.filter((m) => selSet.has(m)).length;
  // 本地有、上游已无（供应商侧删了模型）：不删就在选择器里留着，一调用就报错。
  const gone = profiles.filter((pr) => !upstreamSet.has(pr.id)).map((pr) => pr.id);
  const addCount = upstream.filter((m) => selSet.has(m) && !configured.has(m)).length;
  const dropCount = profiles.filter((pr) => !selSet.has(pr.id)).length;
  const noChange = addCount === 0 && dropCount === 0;
  const changeText =
    pickedCount === 0
      ? "至少勾选 1 个（供应商至少留 1 个档案）"
      : noChange
        ? "已与上游一致，无改动"
        : `将新增 ${addCount} 个、移除 ${dropCount} 个`;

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
            title={`从上游拉取 ${p.id} 的模型列表，勾选后用上游覆盖本地档案（上游已删的会被移除）`}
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
            {fetched.source === "upstream" ? (
              <span className="set-meta">
                上游 {upstream.length} 个 · 本地 {profiles.length} 个
                {gone.length > 0 ? ` · 上游已无 ${gone.length} 个（写入即移除）` : ""}
              </span>
            ) : (
              fetched.error && <span className="set-meta">{fetched.error}</span>
            )}
          </div>

          {fetched.source === "upstream" && upstream.length === 0 && (
            <div className="set-meta">上游没返回模型列表，无法覆盖本地档案</div>
          )}

          {fetched.source === "upstream" && upstream.length > 0 && (
            <>
              <ul className="set-picklist">
                {upstream.map((m) => {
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
                        checked={selSet.has(m)}
                        disabled={busy}
                        onChange={() => onTogglePick(p.id, m)}
                        title={`勾选保留 ${m}（不勾的写入时移除）`}
                        aria-label={`勾选保留 ${m}`}
                      />
                      <span className="set-pickname" title={d?.displayName ? `${d.displayName}（${m}）` : m}>
                        {name}
                      </span>
                      {configured.has(m) && (
                        <span className="badge is-neutral" title={`本地已配置 ${m}`}>
                          已配置
                        </span>
                      )}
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
              {gone.length > 0 && (
                <div className="set-meta" title={`上游已无，覆盖写入时移除：${gone.join("、")}`}>
                  上游已无（写入时移除）：
                  <span className="set-mono">
                    {gone.slice(0, 5).join("、")}
                    {gone.length > 5 ? `…（共 ${gone.length} 个）` : ""}
                  </span>
                </div>
              )}
              <div className="set-row">
                <button
                  className="btn is-ghost"
                  disabled={busy || noChange || pickedCount === 0}
                  onClick={() => onSyncModels(p)}
                  title={`用上游覆盖 ${p.id} 的模型档案：勾选的保留，其余（含上游已无的 ${gone.length} 个）移除`}
                >
                  {busy ? "写入中…" : `用上游覆盖已配置（已选 ${pickedCount}/${upstream.length}）`}
                </button>
                <span className="set-meta">{changeText}</span>
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}
