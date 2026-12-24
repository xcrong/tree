import { useState } from "react";
import type { ProviderInfo, ProviderModelsResult } from "../../types";
import { KIND_LABELS, detailMeta, humanKeySource } from "./providerUtils";

// 单个供应商卡：头信息 + 模型标签墙 + 只读拉取结果（显式确认后才写入档案）。
export default function ProviderCard({
  p,
  fetched,
  loading,
  merr,
  stale,
  busy,
  sel,
  removed,
  armed,
  deletingId,
  onEdit,
  onFetchModels,
  onDelete,
  onArmCancel,
  onTogglePick,
  onSetPickSelection,
  onToggleRemoved,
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
  stale: boolean;
  busy: boolean;
  sel: string[];
  removed: string[];
  armed: boolean;
  deletingId: string | null;
  onEdit: (p: ProviderInfo) => void;
  onFetchModels: (p: ProviderInfo) => void;
  onDelete: (p: ProviderInfo) => void;
  onArmCancel: () => void;
  onTogglePick: (id: string, m: string) => void;
  onSetPickSelection: (id: string, models: string[], select: boolean) => void;
  onToggleRemoved: (id: string, m: string) => void;
  onSyncModels: (p: ProviderInfo, removed: string[]) => void;
  onSwitchModel: (p: ProviderInfo, model: string) => void;
  currentSelection?: { provider: string; model: string };
  switchDisabledReason?: string;
  switchingKey?: string | null;
}) {
  const [queryState, setQueryState] = useState({ id: p.id, text: "" });
  const [syncArmedKey, setSyncArmedKey] = useState<string | null>(null);
  const query = queryState.id === p.id ? queryState.text : "";
  const profiles = p.modelProfiles ?? [];
  const detailOf = (m: string) => (fetched?.details ?? []).find((d) => d.model === m);
  const configured = new Set(profiles.map((pr) => pr.id));
  // 只有上游成功返回才算「权威列表」：source=configured 是兜底回显，不能拿来覆盖。
  const upstream = fetched?.source === "upstream" ? fetched.models : [];
  const upstreamSet = new Set(upstream);
  const selSet = new Set(sel);
  const removedSet = new Set(removed);
  const pickedCount = upstream.filter((m) => selSet.has(m)).length;
  const gone = profiles.filter((pr) => !upstreamSet.has(pr.id));
  const dropped = profiles.filter((pr) => upstreamSet.has(pr.id) && !selSet.has(pr.id));
  const removedGone = gone.filter((pr) => removedSet.has(pr.id));
  const addCount = upstream.filter((m) => selSet.has(m) && !configured.has(m)).length;
  const removeCount = dropped.length + removedGone.length;
  const noChange = addCount === 0 && removeCount === 0;
  const canApply = !stale && !busy && !loading && upstream.length > 0 && !noChange && pickedCount > 0;
  // 应用钮禁用时给出原因，否则用户只看到一个灰掉的「新增 0 · 移除 0」。
  const changeHint =
    pickedCount === 0
      ? "至少勾选 1 个模型（供应商至少留 1 个档案）"
      : noChange
        ? "已与上游一致，无改动"
        : "按上游列表增删模型，既有档案手调项保留";
  const q = query.trim().toLowerCase();
  const shownUpstream = upstream.filter((m) => {
    if (q === "") return true;
    const d = detailOf(m);
    return m.toLowerCase().includes(q) || (d?.displayName ?? "").toLowerCase().includes(q);
  });
  const allShownSelected = shownUpstream.length > 0 && shownUpstream.every((m) => selSet.has(m));

  const syncKey = [p.id, upstream.join(","), sel.join(","), removed.join(",")].join("|");
  const syncArmed = canApply && syncArmedKey === syncKey;

  return (
    <div className="set-card">
      <div className="set-card-head">
        <span className="set-id">{p.id}</span>
        {p.current && <span className="badge is-ok">当前供应商</span>}
        <span className="badge is-neutral">
          {p.kind ? `默认端点 ${KIND_LABELS[p.kind] ?? p.kind}` : "端点逐模型"}
        </span>
        <span className="set-card-actions">
          <button className="btn is-ghost" onClick={() => onEdit(p)} title={`编辑 ${p.id}`}>
            编辑
          </button>
          <button
            className="btn is-ghost"
            onClick={() => onFetchModels(p)}
            disabled={loading}
            title={`只读拉取 ${p.id} 的上游模型列表，不写入配置`}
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
      <div className="set-meta">密钥：{humanKeySource(p.keySource)}</div>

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

      {merr !== "" && <div className="set-error" role="alert">{merr}</div>}
      {fetched && (
        <div className={`set-fetch${stale ? " is-stale" : ""}`}>
          <div className="set-fetch-head">
            <span className={stale ? "badge is-neutral" : "badge is-accent"}>
              {stale ? "上次结果" : "上游拉取"}
            </span>
            <span className="set-meta">
              上游 {upstream.length} · 本地 {profiles.length}
              {stale ? " · 本次拉取失败" : ` · 新增 ${addCount} / 移除 ${removeCount}`}
            </span>
          </div>

          {stale && (
            <div className="set-error set-fetch-stale" role="alert">
              本次拉取失败，下面是上次结果（勾选与应用已禁用）
            </div>
          )}

          {fetched.source === "upstream" && upstream.length === 0 && (
            <div className="set-error">
              上游返回了空列表，无法判断可用模型（检查地址/权限或上游不支持 /models）
            </div>
          )}

          {fetched.source === "upstream" && upstream.length > 0 && (
            <>
              <div className="set-row set-fetch-tools">
                <input
                  className="set-input set-fetch-search"
                  value={query}
                  onChange={(e) => setQueryState({ id: p.id, text: e.target.value })}
                  placeholder="搜索上游模型…"
                  aria-label="搜索上游模型"
                />
                <button
                  type="button"
                  className="btn is-ghost"
                  disabled={busy || stale || shownUpstream.length === 0 || allShownSelected}
                  onClick={() => onSetPickSelection(p.id, shownUpstream, true)}
                  title="全选当前筛选出的上游模型"
                >
                  全选
                </button>
                <button
                  type="button"
                  className="btn is-ghost"
                  disabled={busy || stale || shownUpstream.length === 0 || !shownUpstream.some((m) => selSet.has(m))}
                  onClick={() => onSetPickSelection(p.id, shownUpstream, false)}
                  title="全不选当前筛选出的上游模型"
                >
                  全不选
                </button>
                <span className="set-meta">
                  已选 {pickedCount}/{upstream.length}
                </span>
              </div>

              <ul className="set-picklist">
                {shownUpstream.map((m) => {
                  const d = detailOf(m);
                  const name = d?.displayName?.trim() ? d.displayName : m;
                  const meta = [
                    d && d.displayName?.trim() && d.displayName !== m ? m : "",
                    d ? detailMeta(d) : "",
                  ]
                    .filter((x) => x !== "")
                    .join(" · ");
                  const checked = selSet.has(m);
                  return (
                    <li key={m}>
                      <label className={`set-pickrow set-picklabel${checked ? " is-selected" : ""}`}>
                        <span className="set-checkbox">
                          <input
                            type="checkbox"
                            checked={checked}
                            disabled={busy || stale}
                            onChange={() => onTogglePick(p.id, m)}
                            aria-label={`勾选保留 ${m}`}
                          />
                        </span>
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
                      </label>
                    </li>
                  );
                })}
                {shownUpstream.length === 0 && (
                  <li className="set-pickrow set-meta">没有匹配「{query}」的模型</li>
                )}
              </ul>

              {gone.length > 0 && (
                <div className="set-gone">
                  <div className="set-meta">上游未返回（勾选 = 移除，默认保留）</div>
                  <ul className="set-picklist set-gone-list">
                    {gone.map((pr) => {
                      const checked = removedSet.has(pr.id);
                      return (
                        <li key={pr.id}>
                          <label className={`set-pickrow set-picklabel${checked ? " is-selected is-remove" : ""}`}>
                            <span className="set-checkbox">
                              <input
                                type="checkbox"
                                checked={checked}
                                disabled={busy || stale}
                                onChange={() => onToggleRemoved(p.id, pr.id)}
                                aria-label={`移除上游未返回的 ${pr.id}`}
                              />
                            </span>
                            <span className="set-pickname" title={pr.id}>
                              {pr.id}
                            </span>
                            <span className="badge is-neutral">本地档案</span>
                          </label>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              )}

              <div className="set-row">
                <button
                  className="btn is-ghost"
                  disabled={!canApply}
                  onClick={() => setSyncArmedKey(syncKey)}
                  title="按上游列表增删模型，既有档案手调项保留；点击后先确认"
                >
                  {busy ? "写入中…" : `应用变更（新增 ${addCount} · 移除 ${removeCount}）`}
                </button>
                <span className="set-meta">{changeHint}</span>
              </div>

              {syncArmed && (
                <div className="set-row set-dirty-confirm" role="alertdialog" aria-label="应用模型变更确认">
                  <span>
                    将新增 {addCount}、移除 {removeCount}（其中上游未返回 {removedGone.length}）
                  </span>
                  <button
                    className={`btn is-danger${removeCount > 0 ? " armed" : ""}`}
                    disabled={busy}
                    onClick={() => {
                      setSyncArmedKey(null);
                      onSyncModels(p, removedGone.map((pr) => pr.id));
                    }}
                  >
                    确认应用
                  </button>
                  <button className="btn is-ghost" onClick={() => setSyncArmedKey(null)}>
                    取消
                  </button>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}
