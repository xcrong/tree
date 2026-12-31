import { useState } from "react";
import { useT } from "../../i18n";
import type { ProviderInfo, ProviderModelsResult } from "../../types";
import { KIND_LABELS, detailMeta, humanKeySource } from "./providerUtils";
import styles from "./settings.module.css";
import ui from "../ui.module.css";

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
  onDuplicate,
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
  onDuplicate?: (p: ProviderInfo) => void;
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
  const t = useT();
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
      ? t("至少勾选 1 个模型（供应商至少留 1 个档案）")
      : noChange
        ? t("已与上游一致，无改动")
        : t("按上游列表增删模型，既有档案手调项保留");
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
    <div className={ui.setCard}>
      <div className={styles.setCardHead}>
        <span className={styles.setId}>{p.id}</span>
        {p.current && <span className={`${ui.badge} ${ui.isOk}`}>{t("当前供应商")}</span>}
        <span className={`${ui.badge} ${ui.isNeutral}`}>
          {p.kind ? t("默认端点 {kind}", { kind: KIND_LABELS[p.kind] ?? p.kind }) : t("端点逐模型")}
        </span>
        <span className={styles.setCardActions}>
          <button className={`${ui.btn} ${ui.isGhost}`} onClick={() => onEdit(p)} title={t("编辑 {id}", { id: p.id })}>
            {t("编辑")}
          </button>
          {onDuplicate && (
            <button
              className={`${ui.btn} ${ui.isGhost}`}
              onClick={() => onDuplicate(p)}
              title={t("复制 {id} 的连接与模型档案新建一份（密文 key 不带）", { id: p.id })}
            >
              {t("复制")}
            </button>
          )}
          <button
            className={`${ui.btn} ${ui.isGhost}`}
            onClick={() => onFetchModels(p)}
            disabled={loading}
            title={t("只读拉取 {id} 的上游模型列表，不写入配置", { id: p.id })}
          >
            {loading ? t("模型拉取中…") : t("拉取模型")}
          </button>
          {armed ? (
            <>
              <button
                className={`${ui.btn} ${ui.isDanger} ${ui.armed}`}
                disabled={deletingId === p.id}
                onClick={() => onDelete(p)}
                title={t("确认删除 {id}", { id: p.id })}
              >
                {deletingId === p.id ? t("删除中…") : t("确认删除？")}
              </button>
              <button className={`${ui.btn} ${ui.isGhost}`} disabled={deletingId === p.id} onClick={onArmCancel}>
                {t("取消")}
              </button>
            </>
          ) : (
            <button
              className={`${ui.btn} ${ui.isDanger}`}
              onClick={() => onDelete(p)}
              title={p.current ? t("当前供应商 {id} 不可删，请先切换", { id: p.id }) : t("删除 {id}", { id: p.id })}
              disabled={p.current}
            >
              {t("删除")}
            </button>
          )}
        </span>
      </div>
      <div className={`${styles.setMeta} ${ui.setMono}`}>{p.baseUrl || "—"}</div>
      <div className={styles.setMeta}>{t("密钥：{source}", { source: humanKeySource(p.keySource) })}</div>

      {profiles.length > 0 ? (
        <div className={styles.setModelsSec}>
          <div className={styles.setMeta}>{t("已配置模型（{n}）", { n: profiles.length })}</div>
          <div className={styles.setModelTags}>
            {profiles.map((pr) => {
              const isCur = currentSelection
                ? currentSelection.provider === p.id && currentSelection.model === pr.id
                : p.current && p.model === pr.id;
              const switching = switchingKey === `${p.id}\u001f${pr.id}`;
              const meta = [
                pr.kind ? KIND_LABELS[pr.kind] ?? pr.kind : "",
                pr.contextTokens ? `ctx ${pr.contextTokens}` : "",
                pr.maxOutputTokens ? `out ${pr.maxOutputTokens}` : "",
                pr.thinkingOptions?.length ? pr.thinkingOptions.join("/") : "",
                pr.vision === false ? t("无视觉") : "",
              ].filter((x) => x !== "").join(" · ");
              return (
                <button
                  key={pr.id}
                  type="button"
                  className={`${styles.setModelTag}${isCur ? ` ${styles.isCurrent}` : ""}`}
                  disabled={isCur || switchingKey !== null || !!switchDisabledReason}
                  onClick={() => onSwitchModel(p, pr.id)}
                  title={
                    switching
                      ? t("切换中…")
                      : isCur
                        ? t("正在使用 {model}", { model: pr.id })
                        : switchDisabledReason
                          ? switchDisabledReason
                          : meta
                            ? t("切到 {id} / {model}（{meta}）", { id: p.id, model: pr.id, meta })
                            : t("切到 {id} / {model}（与底栏右下角相同）", { id: p.id, model: pr.id })
                  }
                >
                  {switching ? t("切换中…") : pr.id}
                </button>
              );
            })}
          </div>
        </div>
      ) : (
        <div className={styles.setMeta}>{t("暂无已配置模型，点「拉取模型」添加或点编辑手填")}</div>
      )}

      {merr !== "" && <div className={ui.setError} role="alert">{merr}</div>}
      {fetched && (
        <div className={`${styles.setFetch}${stale ? ` ${styles.isStale}` : ""}`}>
          <div className={styles.setFetchHead}>
            <span className={stale ? `${ui.badge} ${ui.isNeutral}` : `${ui.badge} ${ui.isAccent}`}>
              {stale ? t("上次结果") : t("上游拉取")}
            </span>
            <span className={styles.setMeta}>
              {t("上游 {upstream} · 本地 {local} · {detail}", {
                upstream: upstream.length,
                local: profiles.length,
                detail: stale ? t("本次拉取失败") : t("新增 {add} / 移除 {remove}", { add: addCount, remove: removeCount }),
              })}
            </span>
          </div>

          {stale && (
            <div className={`${ui.setError} ${styles.setFetchStale}`} role="alert">
              {t("本次拉取失败，下面是上次结果（勾选与应用已禁用）")}
            </div>
          )}

          {fetched.source === "upstream" && upstream.length === 0 && (
            <div className={ui.setError}>
              {t("上游返回了空列表，无法判断可用模型（检查地址/权限或上游不支持 /models）")}
            </div>
          )}

          {fetched.source === "upstream" && upstream.length > 0 && (
            <>
              <div className={`${ui.setRow} ${styles.setFetchTools}`}>
                <input
                  className={`${ui.setInput} ${styles.setFetchSearch}`}
                  value={query}
                  onChange={(e) => setQueryState({ id: p.id, text: e.target.value })}
                  placeholder={t("搜索上游模型…")}
                  aria-label={t("搜索上游模型")}
                />
                <button
                  type="button"
                  className={`${ui.btn} ${ui.isGhost}`}
                  disabled={busy || stale || shownUpstream.length === 0 || allShownSelected}
                  onClick={() => onSetPickSelection(p.id, shownUpstream, true)}
                  title={t("全选当前筛选出的上游模型")}
                >
                  {t("全选")}
                </button>
                <button
                  type="button"
                  className={`${ui.btn} ${ui.isGhost}`}
                  disabled={busy || stale || shownUpstream.length === 0 || !shownUpstream.some((m) => selSet.has(m))}
                  onClick={() => onSetPickSelection(p.id, shownUpstream, false)}
                  title={t("全不选当前筛选出的上游模型")}
                >
                  {t("全不选")}
                </button>
                <span className={styles.setMeta}>
                  {t("已选 {picked}/{total}", { picked: pickedCount, total: upstream.length })}
                </span>
              </div>

              <ul className={styles.setPicklist}>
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
                      <label className={`${styles.setPickrow} ${styles.setPicklabel}${checked ? ` ${styles.isSelected}` : ""}`}>
                        <span className={styles.setCheckbox}>
                          <input
                            type="checkbox"
                            checked={checked}
                            disabled={busy || stale}
                            onChange={() => onTogglePick(p.id, m)}
                            aria-label={t("勾选保留 {model}", { model: m })}
                          />
                        </span>
                        <span className={styles.setPickname} title={d?.displayName ? t("{name}（{model}）", { name: d.displayName, model: m }) : m}>
                          {name}
                        </span>
                        {configured.has(m) && (
                          <span className={`${ui.badge} ${ui.isNeutral}`} title={t("本地已配置 {model}", { model: m })}>
                            {t("已配置")}
                          </span>
                        )}
                        {meta !== "" && (
                          <span
                            className={`${styles.setMeta} ${ui.setMono}`}
                            title={d?.nativeEndpoints?.length ? t("{model} · 原生端点：{endpoints}", { model: m, endpoints: d.nativeEndpoints.join(", ") }) : m}
                          >
                            {meta}
                          </span>
                        )}
                      </label>
                    </li>
                  );
                })}
                {shownUpstream.length === 0 && (
                  <li className={`${styles.setPickrow} ${styles.setMeta}`}>{t("没有匹配「{query}」的模型", { query })}</li>
                )}
              </ul>

              {gone.length > 0 && (
                <div className={styles.setGone}>
                  <div className={styles.setMeta}>{t("上游未返回（勾选 = 移除，默认保留）")}</div>
                  <ul className={`${styles.setPicklist} ${styles.setGoneList}`}>
                    {gone.map((pr) => {
                      const checked = removedSet.has(pr.id);
                      return (
                        <li key={pr.id}>
                          <label className={`${styles.setPickrow} ${styles.setPicklabel}${checked ? ` ${styles.isSelected} ${styles.isRemove}` : ""}`}>
                            <span className={styles.setCheckbox}>
                              <input
                                type="checkbox"
                                checked={checked}
                                disabled={busy || stale}
                                onChange={() => onToggleRemoved(p.id, pr.id)}
                                aria-label={t("移除上游未返回的 {model}", { model: pr.id })}
                              />
                            </span>
                            <span className={styles.setPickname} title={pr.id}>
                              {pr.id}
                            </span>
                            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("本地档案")}</span>
                          </label>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              )}

              <div className={ui.setRow}>
                <button
                  className={`${ui.btn} ${ui.isGhost}`}
                  disabled={!canApply}
                  onClick={() => setSyncArmedKey(syncKey)}
                  title={t("按上游列表增删模型，既有档案手调项保留；点击后先确认")}
                >
                  {busy ? t("写入中…") : t("应用变更（新增 {add} · 移除 {remove}）", { add: addCount, remove: removeCount })}
                </button>
                <span className={styles.setMeta}>{changeHint}</span>
              </div>

              {syncArmed && (
                <div className={`${ui.setRow} ${styles.setDirtyConfirm}`} role="alertdialog" aria-label={t("应用模型变更确认")}>
                  <span>
                    {t("将新增 {add}、移除 {remove}（其中上游未返回 {gone}）", { add: addCount, remove: removeCount, gone: removedGone.length })}
                  </span>
                  <button
                    className={`${ui.btn} ${ui.isDanger}${removeCount > 0 ? ` ${ui.armed}` : ""}`}
                    disabled={busy}
                    onClick={() => {
                      setSyncArmedKey(null);
                      onSyncModels(p, removedGone.map((pr) => pr.id));
                    }}
                  >
                    {t("确认应用")}
                  </button>
                  <button className={`${ui.btn} ${ui.isGhost}`} onClick={() => setSyncArmedKey(null)}>
                    {t("取消")}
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
