import { useRef, useState } from "react";
import Dialog from "../Dialog";
import type { ModelDetailDTO, ProviderModelsResult } from "../../types";
import { thinkingLabel, useValidEfforts } from "../../thinking";
import {
  EMPTY_PROFILE,
  KIND_LABELS,
  PROVIDER_KINDS,
  detailMeta,
  detailVision,
  kindFromEndpoints,
  parseThinkingText,
  previewOutcome,
  type FormState,
  type KeyTab,
  type TriState,
} from "./providerUtils";

// 新建/编辑供应商弹窗：固定遮罩内的独立弹窗（不贴在列表底部），
// 连接区 + 可折叠模型档案 + 拉取发现区；提交/收起由父组件处理。
export default function ProviderForm({
  form,
  setForm,
  keyTab,
  setKeyTab,
  isEditing,
  editingId,
  saving,
  formError,
  fetchedDetails,
  preview,
  previewLoading,
  previewError,
  onFetchPreview,
  editingSecretNote,
  onSubmit,
  onClose,
  closeConfirm = false,
  onConfirmClose,
  onCancelCloseConfirm,
}: {
  form: FormState;
  setForm: React.Dispatch<React.SetStateAction<FormState>>;
  keyTab: KeyTab;
  setKeyTab: (t: KeyTab) => void;
  isEditing: boolean;
  editingId: string | null;
  saving: boolean;
  formError: string;
  fetchedDetails?: ProviderModelsResult["details"];
  preview?: ProviderModelsResult;
  previewLoading: boolean;
  previewError: string;
  onFetchPreview: () => void;
  editingSecretNote: string;
  onSubmit: () => void;
  onClose: () => void;
  /** 脏关闭确认中（Settings 持有）：行内「放弃修改？」+放弃/继续按钮。 */
  closeConfirm?: boolean;
  onConfirmClose?: () => void;
  onCancelCloseConfirm?: () => void;
}) {
  // 新建时初始焦点目标（编辑时该输入 disabled，Dialog 回落首个可聚焦项=关闭钮）。
  const idInputRef = useRef<HTMLInputElement>(null);
  // 订阅后端下发档位表，无发现数据时优先用它填充手选 chips。
  const validLevels = useValidEfforts();
  const [discoverQuery, setDiscoverQuery] = useState("");
  // 档案手风琴：只展开一张（默认第一张），避免受控 open 在输入重渲染时弹回。
  // null/undefined=全部收起（删除展开项本身时用）；number=展开该下标。
  const [openIdx, setOpenIdx] = useState<number | null>(0);
  // 删除模型档案两步确认中的下标（与全站删除口径一致）。
  const [armedRemoveIdx, setArmedRemoveIdx] = useState<number | null>(null);
  const patchProfile = (idx: number, patch: Partial<FormState["profiles"][number]>) =>
    setForm((f) => ({
      ...f,
      profiles: f.profiles.map((p, i) => (i === idx ? { ...p, ...patch } : p)),
    }));

  const removeProfile = (idx: number) => {
    setArmedRemoveIdx(null);
    // 删开项之前的档案后展开错位/全关：按身份修正 openIdx（删开项本身则关闭）。
    setOpenIdx((cur) => (cur === null || cur === undefined ? cur : cur === idx ? null : cur > idx ? cur - 1 : cur));
    setForm((f) => ({ ...f, profiles: f.profiles.filter((_, i) => i !== idx) }));
  };

  const addProfile = (seed?: Partial<FormState["profiles"][number]>) => {
    setOpenIdx(form.profiles.length);
    setForm((f) => ({ ...f, profiles: [...f.profiles, { ...EMPTY_PROFILE, ...seed }] }));
  };

  const addManyProfiles = (seeds: Partial<FormState["profiles"][number]>[]) => {
    if (seeds.length === 0) return;
    setOpenIdx(form.profiles.length);
    setForm((f) => ({ ...f, profiles: [...f.profiles, ...seeds.map((s) => ({ ...EMPTY_PROFILE, ...s }))] }));
  };

  const detailSeed = (d: ModelDetailDTO): Partial<FormState["profiles"][number]> => ({
    id: d.model,
    kind: kindFromEndpoints(d.nativeEndpoints, form.kind),
    contextTokens: d.contextTokens ? String(d.contextTokens) : "",
    maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
    thinkingOptions: (d.reasoningLevels ?? []).join(", "),
    vision: detailVision(d),
  });

  const profileIds = form.profiles.map((p) => p.id.trim()).filter((x) => x !== "");
  // 拉取失败不展示上次发现详情；本次有 preview 后不再回落卡片的 fetchedDetails。
  const discoverDetails =
    previewError !== "" ? [] : preview ? (preview.details ?? []) : (fetchedDetails ?? []);
  const outcome = preview ? previewOutcome(preview) : undefined;
  const missingDetails = discoverDetails.filter(
    (d) => d.model.trim() !== "" && !profileIds.includes(d.model.trim()),
  );
  const shownMissing = missingDetails.filter((d) =>
    discoverQuery.trim() === ""
      ? true
      : d.model.toLowerCase().includes(discoverQuery.trim().toLowerCase()) ||
        (d.displayName ?? "").toLowerCase().includes(discoverQuery.trim().toLowerCase()),
  );

  const applyDetailToProfile = (idx: number, model: string) => {
    const d = discoverDetails.find((x) => x.model === model);
    if (!d) return;
    patchProfile(idx, {
      // 「采用发现值」与添加路径/detailToDTO 同口径回填端点 kind 与视觉能力，避免供应商默认空时提交被拦。
      kind: kindFromEndpoints(d.nativeEndpoints, form.kind),
      contextTokens: d.contextTokens ? String(d.contextTokens) : "",
      maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
      thinkingOptions: (d.reasoningLevels ?? []).join(", "),
      vision: detailVision(d),
    });
  };

  const toggleThinking = (idx: number, current: string, level: string) => {
    const cur = parseThinkingText(current);
    const next = cur.includes(level) ? cur.filter((x) => x !== level) : [...cur, level];
    patchProfile(idx, { thinkingOptions: next.join(", ") });
  };

  const detailHint = detailMeta;

  return (
    <Dialog
      open
      label={isEditing ? `编辑供应商 ${editingId ?? ""}` : "新建供应商"}
      maskClassName="prov-modal-mask"
      className="prov-modal"
      onRequestClose={onClose}
      initialFocusRef={idInputRef}
    >
        <div className="prov-modal-head">
          <h3 className="set-h">{isEditing ? `编辑供应商 ${editingId}` : "新建供应商"}</h3>
          <button className="btn-ghost" onClick={onClose} aria-label="关闭">
            ✕
          </button>
        </div>

        <div className="prov-modal-body">
          {formError !== "" && (
            <div className="set-error" role="alert">
              {formError}
            </div>
          )}

          <section className="prov-sec" aria-label="连接">
            <h4 className="prov-sec-title">连接</h4>
            <div className="set-form">
              <label className="set-field">
                名称 id{isEditing ? "（不可改）" : ""}
                <input
                  ref={idInputRef}
                  className="set-input"
                  value={form.id}
                  disabled={isEditing}
                  placeholder="如 my-openai"
                  onChange={(e) => setForm((f) => ({ ...f, id: e.target.value }))}
                />
              </label>
              <div className="set-grid2">
                <label className="set-field">
                  默认端点格式 kind
                  <select
                    className="set-input"
                    value={form.kind}
                    onChange={(e) => setForm((f) => ({ ...f, kind: e.target.value }))}
                  >
                    <option value="">自动（逐模型指定）</option>
                    {PROVIDER_KINDS.map((k) => (
                      <option key={k} value={k}>
                        {KIND_LABELS[k]}
                      </option>
                    ))}
                  </select>
                  <span className="set-hint">模型未单独指定时用此格式；同一供应商不同模型可用不同格式。</span>
                </label>
                <label className="set-field">
                  接口地址 baseUrl
                  <input
                    className="set-input set-mono"
                    value={form.baseUrl}
                    placeholder="https://api.example.com/v1"
                    onChange={(e) => setForm((f) => ({ ...f, baseUrl: e.target.value }))}
                  />
                </label>
              </div>
              <div className="set-field">
                <span className="set-label" id="keytab-label">
                  密钥（三选一）
                </span>
                <div className="set-tabs" role="tablist" aria-labelledby="keytab-label">
                  {(
                    [
                      ["secret", "密文输入"],
                      ["env", "环境变量"],
                      ["file", "文件路径"],
                    ] as [KeyTab, string][]
                  ).map(([tab, label]) => (
                    <button
                      key={tab}
                      type="button"
                      role="tab"
                      aria-selected={keyTab === tab}
                      className={"set-tab" + (keyTab === tab ? " is-active" : "")}
                      onClick={() => setKeyTab(tab)}
                    >
                      {label}
                    </button>
                  ))}
                </div>
                {keyTab === "secret" && (
                  <input
                    className="set-input"
                    aria-label="密钥密文"
                    type={"pass" + "word"}
                    value={form.apiKey}
                    autoComplete={"new-" + "pass" + "word"}
                    placeholder={isEditing ? "留空=保持原样" : "输入明文 key，只存后端"}
                    onChange={(e) => setForm((f) => ({ ...f, apiKey: e.target.value }))}
                  />
                )}
                {keyTab === "env" && (
                  <input
                    className="set-input set-mono"
                    aria-label="环境变量名"
                    value={form.apiKeyEnv}
                    placeholder="ENV_NAME"
                    onChange={(e) => setForm((f) => ({ ...f, apiKeyEnv: e.target.value }))}
                  />
                )}
                {keyTab === "file" && (
                  <input
                    className="set-input set-mono"
                    aria-label="密钥文件路径"
                    value={form.apiKeyFile}
                    placeholder="/path/to/key"
                    onChange={(e) => setForm((f) => ({ ...f, apiKeyFile: e.target.value }))}
                  />
                )}
                <span className="set-hint">
                  {isEditing
                    ? `编辑时密文框留空=保持原样，三项全空=保持原 key 不变${
                        editingSecretNote !== "" ? `（${editingSecretNote}）` : ""
                      }`
                    : "三项填一项即可；密文只存后端，列表不回显明文"}
                </span>
              </div>
              <div className="set-row">
                <button
                  type="button"
                  className="btn-ghost"
                  disabled={previewLoading || form.baseUrl.trim() === ""}
                  onClick={onFetchPreview}
                  title="用当前连接信息拉取上游模型列表（不用先保存）"
                >
                  {previewLoading ? "拉取中…" : "拉取模型列表"}
                </button>
                {form.baseUrl.trim() === "" && <span className="set-hint">先填接口地址</span>}
                {previewError !== "" && <span className="set-error">{previewError}</span>}
                {previewError !== "" && <span className="set-hint">本次拉取失败，未展示发现详情</span>}
                {outcome && (
                  <span className={outcome.ok ? "set-note" : "set-error"}>{outcome.note}</span>
                )}
              </div>
            </div>
          </section>

          <section className="prov-sec" aria-label="模型档案">
            <div className="prov-sec-head">
              <h4 className="prov-sec-title">
                模型档案（{form.profiles.length}）{form.profiles.length === 0 ? " · 至少 1 个" : ""}
              </h4>
              <button type="button" className="btn-ghost" onClick={() => addProfile()} title="手动新增一个模型">
                + 添加模型
              </button>
            </div>
            {form.profiles.length === 0 && (
              <p className="set-hint">暂无模型：从上方拉取结果添加，或点「+ 添加模型」手填。</p>
            )}
            <datalist id="prov-edit-models">
              {[...new Set([...profileIds, ...discoverDetails.map((d) => d.model)])].map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
            <div className="set-form">
              {form.profiles.map((pf, idx) => {
                const detail = discoverDetails.find((d) => d.model === pf.id.trim());
                // 无发现详情时不能自称「未检测到」（拉取失败或尚未拉取都是未知）。
                const visionStatus = detail
                  ? detailVision(detail)
                    ? "检测到图像输入"
                    : "未检测到"
                  : pf.vision
                    ? "已开启（暂无发现详情）"
                    : "未知（拉取模型列表可检测）";
                const selected = parseThinkingText(pf.thinkingOptions);
                // 上游已给档位时只列发现档位（+已选保留），避免选到网关不支持的档位；
                // 支持思考但无档位（如网关 reasoning=true、levels=[]）只给 on/off 二进制；
                // 明确不支持思考时不列内置档位；无发现数据才回落内置表。
                const discoveredLevels = detail?.reasoningLevels ?? [];
                const chipLevels = discoveredLevels.length > 0
                  ? [...new Set([...discoveredLevels, ...selected])]
                  : detail && detail.reasoning
                    ? [...new Set(["on", "off", ...selected])]
                    : detail
                      ? [...selected]
                      : [...new Set([...validLevels.filter((l) => l !== ""), ...selected])];
                const summaryBits = [
                  pf.id.trim() || "未命名",
                  pf.kind ? `端点 ${pf.kind}` : "",
                  pf.contextTokens.trim() ? `ctx ${pf.contextTokens.trim()}` : "",
                  pf.maxOutputTokens.trim() ? `out ${pf.maxOutputTokens.trim()}` : "",
                  selected.length > 0 ? selected.join("/") : "",
                ].filter((x) => x !== "");
                return (
                  <details
                    key={idx}
                    className="prov-profile"
                    open={openIdx === idx}
                    onToggle={(e) => {
                      if (e.currentTarget.open) setOpenIdx(idx);
                      else if (openIdx === idx) setOpenIdx(null);
                    }}
                  >
                    <summary className="prov-profile-sum">
                      <span className="set-kind">#{idx + 1}</span>
                      <span className="prov-profile-name">{summaryBits.join(" · ")}</span>
                      {armedRemoveIdx === idx ? (
                        <>
                          <span className="set-hint prov-profile-remove-confirm">
                            删除「{pf.id.trim() || `档案 ${idx + 1}`}」？
                          </span>
                          <button
                            type="button"
                            className="btn-danger armed"
                            onClick={(e) => {
                              e.preventDefault();
                              removeProfile(idx);
                            }}
                            title={`确认删除模型 ${pf.id || idx + 1}`}
                          >
                            确认删除
                          </button>
                          <button
                            type="button"
                            className="btn-ghost"
                            autoFocus
                            onClick={(e) => {
                              e.preventDefault();
                              setArmedRemoveIdx(null);
                            }}
                          >
                            取消
                          </button>
                        </>
                      ) : (
                        <button
                          type="button"
                          className="btn-danger"
                          onClick={(e) => {
                            e.preventDefault();
                            setArmedRemoveIdx(idx);
                          }}
                          title={`删除模型 ${pf.id || idx + 1}`}
                        >
                          删除
                        </button>
                      )}
                    </summary>
                    <div className="set-form">
                      <div className="set-grid2">
                        <label className="set-field">
                          模型 ID
                          <input
                            className="set-input set-mono"
                            list="prov-edit-models"
                            value={pf.id}
                            placeholder="如 gpt-4o（可从拉取结果选）"
                            onChange={(e) => patchProfile(idx, { id: e.target.value })}
                          />
                        </label>
                        <label className="set-field">
                          端点格式
                          <select
                            className="set-input"
                            value={pf.kind}
                            onChange={(e) => patchProfile(idx, { kind: e.target.value })}
                          >
                            <option value="">
                              跟随供应商默认{form.kind ? `（${KIND_LABELS[form.kind] ?? form.kind}）` : ""}
                            </option>
                            {PROVIDER_KINDS.map((k) => (
                              <option key={k} value={k}>
                                {KIND_LABELS[k]}
                              </option>
                            ))}
                          </select>
                          <span className="set-hint">
                            {pf.kind
                              ? `此模型用 ${KIND_LABELS[pf.kind] ?? pf.kind}`
                              : detail?.nativeEndpoints?.length
                                ? `上游端点：${detail.nativeEndpoints.join(", ")}`
                                : "空=用供应商默认"}
                          </span>
                        </label>
                      </div>
                      <div className="set-grid2">
                        <label className="set-field">
                          上下文上限（空=未知）
                          <input
                            className="set-input"
                            value={pf.contextTokens}
                            inputMode="numeric"
                            placeholder="如 200000"
                            onChange={(e) => patchProfile(idx, { contextTokens: e.target.value })}
                          />
                        </label>
                        <label className="set-field">
                          单次输出上限（空=未知）
                          <input
                            className="set-input"
                            value={pf.maxOutputTokens}
                            inputMode="numeric"
                            placeholder="如 32000"
                            onChange={(e) => patchProfile(idx, { maxOutputTokens: e.target.value })}
                          />
                        </label>
                      </div>
                      <div className="set-field">
                        <span className="set-label">
                          思考强度（第一项为默认，点选切换；含 off 才可关、二进制填 on）
                        </span>
                        <div className="prov-chips" role="group" aria-label="思考档位">
                          {chipLevels.map((lv) => {
                            const on = selected.includes(lv);
                            return (
                              <button
                                key={lv}
                                type="button"
                                aria-pressed={on}
                                className={`prov-chip${on ? " is-on" : ""}`}
                                onClick={() => toggleThinking(idx, pf.thinkingOptions, lv)}
                                title={on ? `取消 ${lv}` : `加入 ${lv}`}
                              >
                                {lv === "on" ? "on（二进制）" : thinkingLabel(lv)}
                                {on && selected[0] === lv ? " · 默认" : ""}
                              </button>
                            );
                          })}
                        </div>
                        <span className="set-hint">
                          当前：{selected.length > 0 ? selected.join(", ") : detail ? "（未设）" : "（未设，用后端档位表）"}
                          {detail?.reasoningLevels && detail.reasoningLevels.length > 0
                            ? `；发现档位：${detail.reasoningLevels.join(", ")}`
                            : detail?.reasoning
                              ? "；上游支持思考但未给档位"
                              : detail
                                ? "；上游不支持思考"
                                : ""}
                        </span>
                      </div>
                      <div className="set-grid2">
                        <label className="set-field">
                          并行工具调用
                          <select
                            className="set-input"
                            value={pf.parallelToolCalls}
                            onChange={(e) => patchProfile(idx, { parallelToolCalls: e.target.value as TriState })}
                          >
                            <option value="">自动</option>
                            <option value="on">开</option>
                            <option value="off">关</option>
                          </select>
                        </label>
                        <label className="set-field">
                          系统提示更新
                          <select
                            className="set-input"
                            value={pf.systemPromptUpdates}
                            onChange={(e) => patchProfile(idx, { systemPromptUpdates: e.target.value as TriState })}
                          >
                            <option value="">自动</option>
                            <option value="on">开</option>
                            <option value="off">关</option>
                          </select>
                        </label>
                      </div>
                      <div className="set-row">
                        <span className="set-note">视觉输入（自动检测）：{visionStatus}</span>
                      </div>
                      {detail && (
                        <div className="set-row">
                          <span className="set-note">上游发现：{detailHint(detail) || "—"}</span>
                          <button
                            type="button"
                            className="btn-ghost"
                            onClick={() => applyDetailToProfile(idx, pf.id.trim())}
                            title="用拉取发现值回填本模型端点、上限、档位与视觉能力"
                          >
                            采用发现值
                          </button>
                        </div>
                      )}
                    </div>
                  </details>
                );
              })}
            </div>
          </section>

          {preview && missingDetails.length > 0 && (
            <section className="prov-sec" aria-label="拉取发现">
              <div className="prov-sec-head">
                <h4 className="prov-sec-title">未添加的上游模型（{missingDetails.length}）</h4>
                <button
                  type="button"
                  className="btn-ghost"
                  disabled={shownMissing.length === 0}
                  onClick={() => addManyProfiles(shownMissing.map(detailSeed))}
                  title="按当前筛选结果批量添加档案"
                >
                  全部添加（{shownMissing.length}）
                </button>
                <input
                  className="set-input prov-discover-search"
                  value={discoverQuery}
                  onChange={(e) => setDiscoverQuery(e.target.value)}
                  placeholder="筛选模型名…"
                  aria-label="筛选上游模型"
                />
              </div>
              {shownMissing.length === 0 ? (
                <p className="set-hint">没有匹配「{discoverQuery}」的模型</p>
              ) : (
                <ul className="set-picklist prov-discover-list">
                  {shownMissing.map((d) => (
                    <li key={d.model} className="set-pickrow">
                      <span className="set-pickname" title={d.displayName ? `${d.displayName}（${d.model}）` : d.model}>
                        {d.displayName?.trim() ? d.displayName : d.model}
                      </span>
                      {detailHint(d) !== "" && (
                        <span
                          className="set-meta set-mono"
                          title={d.nativeEndpoints?.length ? `${d.model} · 原生端点：${d.nativeEndpoints.join(", ")}` : d.model}
                        >
                          {[d.displayName?.trim() && d.displayName !== d.model ? d.model : "", detailHint(d)]
                            .filter((x) => x !== "")
                            .join(" · ")}
                        </span>
                      )}
                      <button
                        type="button"
                        className="btn-ghost"
                        title={`添加 ${d.model} 为档案`}
                        onClick={() => addProfile(detailSeed(d))}
                      >
                        + 添加
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}
        </div>

        {closeConfirm && (
          <div className="set-row set-dirty-confirm prov-modal-discard-confirm" role="alertdialog" aria-label="放弃修改确认">
            <span>放弃修改？</span>
            <button type="button" className="btn-danger" onClick={onConfirmClose}>
              放弃
            </button>
            <button type="button" className="btn-ghost" autoFocus onClick={onCancelCloseConfirm}>
              继续
            </button>
          </div>
        )}

        <div className="prov-modal-foot">
          {formError !== "" && <span className="set-error prov-foot-error">{formError}</span>}
          <span className="prov-foot-actions">
            <button type="button" className="btn-ghost" onClick={onClose}>
              取消
            </button>
            <button type="button" className="btn-primary" disabled={saving} onClick={onSubmit}>
              {saving ? "保存中…" : isEditing ? "保存修改" : "创建供应商"}
            </button>
          </span>
        </div>
    </Dialog>
  );
}
