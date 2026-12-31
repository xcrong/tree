import { useRef, useState } from "react";
import { useT } from "../../i18n";
import Dialog from "../Dialog";
import type { ModelDetailDTO, ProviderModelsResult } from "../../types";
import { thinkingLabel, useValidEfforts } from "../../thinking";
import {
  EMPTY_PROFILE,
  KIND_LABELS,
  PROVIDER_KINDS,
  boolPtrToTri,
  detailMeta,
  detailVision,
  kindFromEndpoints,
  parseThinkingText,
  previewOutcome,
  validateProviderForm,
  type FormField,
  type FormState,
  type KeyTab,
  type TriState,
} from "./providerUtils";
import styles from "./settings.module.css";
import ui from "../ui.module.css";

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
  existingIds = [],
  dirty = false,
  onSubmit,
  onClose,
  closeConfirm = false,
  onConfirmClose,
  onCancelCloseConfirm,
}: {
  form: FormState;
  setForm: React.Dispatch<React.SetStateAction<FormState>>;
  keyTab: KeyTab;
  setKeyTab: (tab: KeyTab) => void;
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
  /** 已有供应商 id（新建重名即时校验）。 */
  existingIds?: string[];
  /** 有未保存修改（页脚提示）。 */
  dirty?: boolean;
  onSubmit: () => void;
  onClose: () => void;
  /** 脏关闭确认中（Settings 持有）：行内「放弃修改？」+放弃/继续按钮。 */
  closeConfirm?: boolean;
  onConfirmClose?: () => void;
  onCancelCloseConfirm?: () => void;
}) {
  const t = useT();
  const keyTabLabel: Record<KeyTab, string> = {
    secret: t("密文输入"),
    env: t("环境变量"),
    file: t("文件路径"),
  };
  // 新建时初始焦点目标（编辑时该输入 disabled，Dialog 回落首个可聚焦项=关闭钮）。
  const idInputRef = useRef<HTMLInputElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  // 订阅后端下发档位表，无发现数据时优先用它填充手选 chips。
  const validLevels = useValidEfforts();
  const [discoverQuery, setDiscoverQuery] = useState("");
  // 档案手风琴：只展开一张（默认第一张），避免受控 open 在输入重渲染时弹回。
  // null/undefined=全部收起（删除展开项本身时用）；number=展开该下标。
  const [openIdx, setOpenIdx] = useState<number | null>(0);
  // 删除模型档案两步确认中的下标（与全站删除口径一致）。
  const [armedRemoveIdx, setArmedRemoveIdx] = useState<number | null>(null);
  const [showSecret, setShowSecret] = useState(false);
  // 校验显形时机：字段失焦后、或点过保存后；没碰过的必填项不一打开就满屏红。
  const [touched, setTouched] = useState<Set<string>>(new Set());
  const [attempted, setAttempted] = useState(false);
  const touch = (k: string) => setTouched((prev) => (prev.has(k) ? prev : new Set(prev).add(k)));
  const { errors, warnings } = validateProviderForm(form, keyTab, { isEditing, existingIds });
  const issueFor = (field: FormField, profileIdx = -1) => {
    const key = profileIdx >= 0 ? `${field}:${profileIdx}` : field;
    if (!attempted && !touched.has(key)) return undefined;
    return errors.find((e) => e.field === field && e.profileIdx === profileIdx);
  };
  const warnFor = (field: FormField, profileIdx = -1) =>
    warnings.find((e) => e.field === field && e.profileIdx === profileIdx);
  const profileHasError = (idx: number) => errors.some((e) => e.profileIdx === idx);
  const submit = () => {
    setAttempted(true);
    if (errors.length > 0) {
      const first = errors[0];
      if (first.profileIdx >= 0) setOpenIdx(first.profileIdx);
      // 焦点落到第一处错误（档案先展开再聚焦），不用满弹窗找红字。
      requestAnimationFrame(() => {
        bodyRef.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
      });
      return;
    }
    onSubmit();
  };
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

  const duplicateProfile = (idx: number) => {
    setOpenIdx(idx + 1);
    setForm((f) => ({
      ...f,
      profiles: [...f.profiles.slice(0, idx + 1), { ...f.profiles[idx], id: "" }, ...f.profiles.slice(idx + 1)],
    }));
  };
  const moveProfile = (idx: number, dir: -1 | 1) => {
    const j = idx + dir;
    if (j < 0 || j >= form.profiles.length) return;
    setOpenIdx(j);
    setForm((f) => {
      const next = [...f.profiles];
      [next[idx], next[j]] = [next[j], next[idx]];
      return { ...f, profiles: next };
    });
  };

  const detailSeed = (d: ModelDetailDTO): Partial<FormState["profiles"][number]> => ({
    id: d.model,
    kind: kindFromEndpoints(d.nativeEndpoints, form.kind),
    contextTokens: d.contextTokens ? String(d.contextTokens) : "",
    maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
    thinkingOptions: (d.reasoningLevels ?? []).join(", "),
    vision: boolPtrToTri(detailVision(d)),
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
      // 「采用发现值」与添加路径/detailToDTO 同口径回填端点 kind、上限、档位与视觉三态，避免供应商默认空时提交被拦。
      kind: kindFromEndpoints(d.nativeEndpoints, form.kind),
      contextTokens: d.contextTokens ? String(d.contextTokens) : "",
      maxOutputTokens: d.maxOutputTokens ? String(d.maxOutputTokens) : "",
      thinkingOptions: (d.reasoningLevels ?? []).join(", "),
      vision: boolPtrToTri(detailVision(d)),
    });
  };

  const toggleThinking = (idx: number, current: string, level: string) => {
    const cur = parseThinkingText(current);
    // 未选=加入；已选非默认=提为默认（第一项）；已是默认=取消。
    const next = !cur.includes(level)
      ? [...cur, level]
      : cur[0] === level
        ? cur.filter((x) => x !== level)
        : [level, ...cur.filter((x) => x !== level)];
    patchProfile(idx, { thinkingOptions: next.join(", ") });
  };

  const detailHint = detailMeta;
  const idIssue = issueFor("id");
  const baseUrlIssue = issueFor("baseUrl");
  const baseUrlWarn = warnFor("baseUrl");
  const keyIssue = issueFor("key");
  const keyWarn = warnFor("key");
  const profilesIssue = issueFor("profiles");

  return (
    <Dialog
      open
      label={isEditing ? t("编辑供应商 {id}", { id: editingId ?? "" }) : t("新建供应商")}
      maskClassName={styles.provModalMask}
      className={styles.provModal}
      onRequestClose={onClose}
      initialFocusRef={idInputRef}
    >
        <div className={styles.provModalHead}>
          <h3 className={ui.setH}>{isEditing ? t("编辑供应商 {id}", { id: editingId ?? "" }) : t("新建供应商")}</h3>
          <button className={ui.btnGhost} onClick={onClose} aria-label={t("关闭")}>
            ✕
          </button>
        </div>

        <div
          ref={bodyRef}
          className={styles.provModalBody}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && !saving) {
              e.preventDefault();
              submit();
            }
          }}
        >
          {formError !== "" && (
            <div className={ui.setError} role="alert">
              {formError}
            </div>
          )}

          <section className={styles.provSec} aria-label={t("连接")}>
            <h4 className={styles.provSecTitle}>{t("连接")}</h4>
            <div className={styles.setForm}>
              <label className={styles.setField}>
                {isEditing ? t("名称 id（不可改）") : t("名称 id")}
                <input
                  ref={idInputRef}
                  className={`${ui.setInput}${idIssue ? ` ${styles.setInputInvalid}` : ""}`}
                  value={form.id}
                  disabled={isEditing}
                  aria-invalid={!!idIssue}
                  placeholder={t("如 my-openai")}
                  onBlur={() => touch("id")}
                  onChange={(e) => setForm((f) => ({ ...f, id: e.target.value }))}
                />
                {idIssue && <span className={styles.setFieldError} role="alert">{idIssue!.message}</span>}
              </label>
              <div className={styles.setGrid2}>
                <label className={styles.setField}>
                  {t("默认端点格式 kind")}
                  <select
                    className={ui.setInput}
                    value={form.kind}
                    onChange={(e) => setForm((f) => ({ ...f, kind: e.target.value }))}
                  >
                    <option value="">{t("自动（逐模型指定）")}</option>
                    {PROVIDER_KINDS.map((k) => (
                      <option key={k} value={k}>
                        {KIND_LABELS[k]}
                      </option>
                    ))}
                  </select>
                  <span className={styles.setHint}>{t("模型未单独指定时用此格式；同一供应商不同模型可用不同格式。")}</span>
                </label>
                <label className={styles.setField}>
                  {t("接口地址 baseUrl")}
                  <input
                    className={`${ui.setInput} ${ui.setMono}${baseUrlIssue ? ` ${styles.setInputInvalid}` : ""}`}
                    value={form.baseUrl}
                    aria-invalid={!!baseUrlIssue}
                    placeholder={t("https://api.example.com/v1")}
                    onBlur={() => touch("baseUrl")}
                    onChange={(e) => setForm((f) => ({ ...f, baseUrl: e.target.value }))}
                  />
                  {baseUrlIssue ? (
                    <span className={styles.setFieldError} role="alert">{baseUrlIssue!.message}</span>
                  ) : baseUrlWarn ? (
                    <span className={styles.setFieldWarn}>{baseUrlWarn!.message}</span>
                  ) : form.baseUrl.trim().endsWith("/") ? (
                    <span className={styles.setHint}>{t("尾部斜杠保存时自动去掉")}</span>
                  ) : null}
                </label>
              </div>
              <div className={styles.setField}>
                <span className={styles.setLabel} id="keytab-label">
                  {t("密钥（三选一）")}
                </span>
                <div className={styles.setTabs} role="tablist" aria-labelledby="keytab-label">
                  {(["secret", "env", "file"] as KeyTab[]).map((tab) => (
                    <button
                      key={tab}
                      type="button"
                      role="tab"
                      aria-selected={keyTab === tab}
                      className={`${styles.setTab}${keyTab === tab ? ` ${styles.isActive}` : ""}`}
                      onClick={() => setKeyTab(tab)}
                    >
                      {keyTabLabel[tab]}
                      {((tab === "secret" && form.apiKey.trim() !== "") ||
                        (tab === "env" && form.apiKeyEnv.trim() !== "") ||
                        (tab === "file" && form.apiKeyFile.trim() !== "")) && (
                        <span className={styles.setTabDot} aria-label={t("已填")} />
                      )}
                    </button>
                  ))}
                </div>
                {keyTab === "secret" && (
                  <span className={styles.setSecretRow}>
                    <input
                      className={`${ui.setInput} ${ui.setMono}${keyIssue ? ` ${styles.setInputInvalid}` : ""}`}
                      aria-label={t("密钥密文")}
                      aria-invalid={!!keyIssue}
                      type={showSecret ? "text" : "pass" + "word"}
                      value={form.apiKey}
                      autoComplete={"new-" + "pass" + "word"}
                      placeholder={isEditing ? t("留空=保持原样") : t("输入明文 key，只存后端")}
                      onBlur={() => touch("key")}
                      onChange={(e) => setForm((f) => ({ ...f, apiKey: e.target.value }))}
                    />
                    <button
                      type="button"
                      className={ui.btnGhost}
                      aria-pressed={showSecret}
                      onClick={() => setShowSecret((v) => !v)}
                      title={t("核对粘贴的 key 有没有多空格或截断")}
                    >
                      {showSecret ? t("隐藏") : t("显示")}
                    </button>
                  </span>
                )}
                {keyTab === "env" && (
                  <input
                    className={`${ui.setInput} ${ui.setMono}`}
                    aria-label={t("环境变量名")}
                    value={form.apiKeyEnv}
                    aria-invalid={!!keyIssue}
                    placeholder={t("ENV_NAME")}
                    onBlur={() => touch("key")}
                    onChange={(e) => setForm((f) => ({ ...f, apiKeyEnv: e.target.value }))}
                  />
                )}
                {keyTab === "file" && (
                  <input
                    className={`${ui.setInput} ${ui.setMono}`}
                    aria-label={t("密钥文件路径")}
                    value={form.apiKeyFile}
                    aria-invalid={!!keyIssue}
                    placeholder={t("/path/to/key")}
                    onBlur={() => touch("key")}
                    onChange={(e) => setForm((f) => ({ ...f, apiKeyFile: e.target.value }))}
                  />
                )}
                {keyIssue ? (
                  <span className={styles.setFieldError} role="alert">{keyIssue!.message}</span>
                ) : keyWarn ? (
                  <span className={styles.setFieldWarn}>{keyWarn!.message}</span>
                ) : null}
                <span className={styles.setHint}>
                  {isEditing
                    ? t("编辑时密文框留空=保持原样，三项全空=保持原 key 不变{note}", {
                        note: editingSecretNote !== "" ? t("（{note}）", { note: editingSecretNote }) : "",
                      })
                    : t("三项填一项即可；密文只存后端，列表不回显明文")}
                </span>
              </div>
              <div className={ui.setRow}>
                <button
                  type="button"
                  className={ui.btnGhost}
                  disabled={previewLoading || form.baseUrl.trim() === ""}
                  onClick={onFetchPreview}
                  title={t("用当前连接信息拉取上游模型列表（不用先保存）")}
                >
                  {previewLoading ? t("模型拉取中…") : t("拉取模型列表")}
                </button>
                {form.baseUrl.trim() === "" && <span className={styles.setHint}>{t("先填接口地址")}</span>}
                {previewError !== "" && <span className={ui.setError}>{previewError}</span>}
                {previewError !== "" && <span className={styles.setHint}>{t("本次拉取失败，未展示发现详情")}</span>}
                {outcome && (
                  <span className={outcome.ok ? ui.setNote : ui.setError}>{outcome.note}</span>
                )}
              </div>
            </div>
          </section>

          <section className={styles.provSec} aria-label={t("模型档案")}>
            <div className={styles.provSecHead}>
              <h4 className={styles.provSecTitle}>
                {t("模型档案（{n}）{extra}", { n: form.profiles.length, extra: form.profiles.length === 0 ? t(" · 至少 1 个") : "" })}
              </h4>
              <button type="button" className={ui.btnGhost} onClick={() => addProfile()} title={t("手动新增一个模型")}>
                {t("+ 添加模型")}
              </button>
            </div>
            {form.profiles.length === 0 && (
              <div className={styles.setEmptyProfiles}>
                <p className={styles.setHint}>{t("暂无模型：从上方拉取结果添加，或点「+ 添加模型」手填。")}</p>
                <button type="button" className={ui.btnPrimary} onClick={() => addProfile()}>
                  {t("+ 添加模型")}
                </button>
                {profilesIssue && <span className={styles.setFieldError} role="alert">{profilesIssue!.message}</span>}
              </div>
            )}
            <datalist id="prov-edit-models">
              {[...new Set([...profileIds, ...discoverDetails.map((d) => d.model)])].map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
            <div className={styles.setForm}>
              {form.profiles.map((pf, idx) => {
                const detail = discoverDetails.find((d) => d.model === pf.id.trim());
                const selected = parseThinkingText(pf.thinkingOptions);
                const visionHint = detail
                  ? detail.vision === true
                    ? t("上游检测到图像输入")
                    : detail.vision === false
                      ? t("上游声明不支持图像输入")
                      : t("上游未说明图像能力，默认支持")
                  : pf.vision === "on"
                    ? t("已设为支持（暂无发现详情）")
                    : pf.vision === "off"
                      ? t("已设为不支持（暂无发现详情）")
                      : t("默认支持（拉取模型列表可查看上游声明）");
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
                  pf.id.trim() || t("未命名"),
                  pf.kind ? t("端点 {kind}", { kind: pf.kind }) : "",
                  pf.contextTokens.trim() ? `ctx ${pf.contextTokens.trim()}` : "",
                  pf.maxOutputTokens.trim() ? `out ${pf.maxOutputTokens.trim()}` : "",
                  selected.length > 0 ? selected.join("/") : "",
                ].filter((x) => x !== "");
                const pidIssue = issueFor("profileId", idx);
                const kindIssue = issueFor("profileKind", idx);
                const ctxIssue = issueFor("contextTokens", idx);
                const outIssue = issueFor("maxOutputTokens", idx);
                const outWarn = warnFor("maxOutputTokens", idx);
                return (
                  <details
                    key={idx}
                    className={styles.provProfile}
                    open={openIdx === idx}
                    onToggle={(e) => {
                      if (e.currentTarget.open) setOpenIdx(idx);
                      else if (openIdx === idx) setOpenIdx(null);
                    }}
                  >
                    <summary className={styles.provProfileSum}>
                      <span className={ui.setKind}>#{idx + 1}</span>
                      <span className={styles.provProfileName}>{summaryBits.join(" · ")}</span>
                      {attempted && profileHasError(idx) && (
                        <span className={`${ui.badge} ${ui.isDanger}`}>{t("待修正")}</span>
                      )}
                      {armedRemoveIdx === idx ? (
                        <>
                          <span className={`${styles.setHint} ${styles.provProfileRemoveConfirm}`}>
                            {t("删除「{name}」？", { name: pf.id.trim() || t("档案 {n}", { n: idx + 1 }) })}
                          </span>
                          <button
                            type="button"
                            className={`${ui.btnDanger} ${ui.armed}`}
                            onClick={(e) => {
                              e.preventDefault();
                              removeProfile(idx);
                            }}
                            title={t("确认删除模型 {name}", { name: pf.id || idx + 1 })}
                          >
                            {t("确认删除")}
                          </button>
                          <button
                            type="button"
                            className={ui.btnGhost}
                            autoFocus
                            onClick={(e) => {
                              e.preventDefault();
                              setArmedRemoveIdx(null);
                            }}
                          >
                            {t("取消")}
                          </button>
                        </>
                      ) : (
                        <>
                        <button
                          type="button"
                          className={ui.btnGhost}
                          disabled={idx === 0}
                          onClick={(e) => { e.preventDefault(); moveProfile(idx, -1); }}
                          title={t("上移档案")}
                          aria-label={t("上移档案 {n}", { n: idx + 1 })}
                        >
                          ↑
                        </button>
                        <button
                          type="button"
                          className={ui.btnGhost}
                          disabled={idx === form.profiles.length - 1}
                          onClick={(e) => { e.preventDefault(); moveProfile(idx, 1); }}
                          title={t("下移档案")}
                          aria-label={t("下移档案 {n}", { n: idx + 1 })}
                        >
                          ↓
                        </button>
                        <button
                          type="button"
                          className={ui.btnGhost}
                          onClick={(e) => { e.preventDefault(); duplicateProfile(idx); }}
                          title={t("复制这份档案的端点/上限/档位，只需改模型 ID")}
                        >
                          {t("复制")}
                        </button>
                        <button
                          type="button"
                          className={ui.btnDanger}
                          onClick={(e) => {
                            e.preventDefault();
                            setArmedRemoveIdx(idx);
                          }}
                          title={t("删除模型 {name}", { name: pf.id || idx + 1 })}
                        >
                          {t("删除")}
                        </button>
                        </>
                      )}
                    </summary>
                    <div className={styles.setForm}>
                      <div className={styles.setGrid2}>
                        <label className={styles.setField}>
                          {t("模型 ID")}
                          <input
                            className={`${ui.setInput} ${ui.setMono}${pidIssue ? ` ${styles.setInputInvalid}` : ""}`}
                            list="prov-edit-models"
                            value={pf.id}
                            aria-invalid={!!pidIssue}
                            placeholder={t("如 gpt-4o（可从拉取结果选）")}
                            onBlur={() => touch(`profileId:${idx}`)}
                            onChange={(e) => patchProfile(idx, { id: e.target.value })}
                          />
                          {pidIssue && (
                            <span className={styles.setFieldError} role="alert">{pidIssue!.message}</span>
                          )}
                        </label>
                        <label className={styles.setField}>
                          {t("端点格式")}
                          <select
                            className={`${ui.setInput}${kindIssue ? ` ${styles.setInputInvalid}` : ""}`}
                            aria-invalid={!!kindIssue}
                            value={pf.kind}
                            onChange={(e) => patchProfile(idx, { kind: e.target.value })}
                          >
                            <option value="">
                              {t("跟随供应商默认{kind}", { kind: form.kind ? t("（{kind}）", { kind: KIND_LABELS[form.kind] ?? form.kind }) : "" })}
                            </option>
                            {PROVIDER_KINDS.map((k) => (
                              <option key={k} value={k}>
                                {KIND_LABELS[k]}
                              </option>
                            ))}
                          </select>
                          <span className={styles.setHint}>
                            {pf.kind
                              ? t("此模型用 {kind}", { kind: KIND_LABELS[pf.kind] ?? pf.kind })
                              : detail?.nativeEndpoints?.length
                                ? t("上游端点：{endpoints}", { endpoints: detail.nativeEndpoints.join(", ") })
                                : t("空=用供应商默认")}
                          </span>
                          {kindIssue && (
                            <span className={styles.setFieldError} role="alert">{kindIssue!.message}</span>
                          )}
                        </label>
                      </div>
                      <div className={styles.setGrid2}>
                        <label className={styles.setField}>
                          {t("上下文上限（空=默认 300000）")}
                          <input
                            className={`${ui.setInput}${ctxIssue ? ` ${styles.setInputInvalid}` : ""}`}
                            value={pf.contextTokens}
                            inputMode="numeric"
                            aria-invalid={!!ctxIssue}
                            placeholder={t("如 128k / 1m，空=默认")}
                            onBlur={() => touch(`contextTokens:${idx}`)}
                            onChange={(e) => patchProfile(idx, { contextTokens: e.target.value })}
                          />
                          {ctxIssue && (
                            <span className={styles.setFieldError} role="alert">{ctxIssue!.message}</span>
                          )}
                        </label>
                        <label className={styles.setField}>
                          {t("单次输出上限（空=默认 32000）")}
                          <input
                            className={`${ui.setInput}${outIssue ? ` ${styles.setInputInvalid}` : ""}`}
                            value={pf.maxOutputTokens}
                            inputMode="numeric"
                            aria-invalid={!!outIssue}
                            placeholder={t("如 32k，空=默认")}
                            onBlur={() => touch(`maxOutputTokens:${idx}`)}
                            onChange={(e) => patchProfile(idx, { maxOutputTokens: e.target.value })}
                          />
                          {outIssue ? (
                            <span className={styles.setFieldError} role="alert">{outIssue!.message}</span>
                          ) : outWarn ? (
                            <span className={styles.setFieldWarn}>{outWarn!.message}</span>
                          ) : null}
                        </label>
                      </div>
                      <div className={styles.setField}>
                        <span className={styles.setLabel}>
                          {t("思考强度（第一项为默认；点已选档位提为默认，再点取消；含 off 才可关）")}
                        </span>
                        <div className={styles.provChips} role="group" aria-label={t("思考档位")}>
                          {chipLevels.map((lv) => {
                            const on = selected.includes(lv);
                            return (
                              <button
                                key={lv}
                                type="button"
                                aria-pressed={on}
                                className={`${styles.provChip}${on ? ` ${styles.isOn}` : ""}`}
                                onClick={() => toggleThinking(idx, pf.thinkingOptions, lv)}
                                title={!on ? t("加入 {level}", { level: lv }) : selected[0] === lv ? t("取消 {level}", { level: lv }) : t("把 {level} 设为默认", { level: lv })}
                              >
                                {lv === "on" ? t("on（二进制）") : thinkingLabel(lv)}
                                {on && selected[0] === lv ? t(" · 默认") : ""}
                              </button>
                            );
                          })}
                        </div>
                        <span className={styles.setHint}>
                          {t("当前：{current}{extra}", {
                            current: selected.length > 0 ? selected.join(", ") : detail ? t("（未设）") : t("（未设，用后端档位表）"),
                            extra: detail?.reasoningLevels && detail.reasoningLevels.length > 0
                              ? t("；发现档位：{levels}", { levels: detail.reasoningLevels.join(", ") })
                              : detail?.reasoning
                                ? t("；上游支持思考但未给档位")
                                : detail
                                  ? t("；上游不支持思考")
                                  : "",
                          })}
                        </span>
                      </div>
                      <details className={styles.provAdvanced} open={pf.parallelToolCalls !== "" || pf.systemPromptUpdates !== ""}>
                        <summary className={styles.provAdvancedSum}>{t("高级（并行工具调用 / 系统提示更新）")}</summary>
                      <div className={styles.setGrid2}>
                        <label className={styles.setField}>
                          {t("并行工具调用")}
                          <select
                            className={ui.setInput}
                            value={pf.parallelToolCalls}
                            onChange={(e) => patchProfile(idx, { parallelToolCalls: e.target.value as TriState })}
                          >
                            <option value="">{t("自动")}</option>
                            <option value="on">{t("开")}</option>
                            <option value="off">{t("关")}</option>
                          </select>
                        </label>
                        <label className={styles.setField}>
                          {t("系统提示更新")}
                          <select
                            className={ui.setInput}
                            value={pf.systemPromptUpdates}
                            onChange={(e) => patchProfile(idx, { systemPromptUpdates: e.target.value as TriState })}
                          >
                            <option value="">{t("自动")}</option>
                            <option value="on">{t("开")}</option>
                            <option value="off">{t("关")}</option>
                          </select>
                        </label>
                      </div>
                      </details>
                      <label className={styles.setField}>
                        {t("视觉输入（图像）")}
                        <select
                          className={ui.setInput}
                          value={pf.vision}
                          onChange={(e) => patchProfile(idx, { vision: e.target.value as TriState })}
                        >
                          <option value="">{t("自动（默认支持）")}</option>
                          <option value="on">{t("支持")}</option>
                          <option value="off">{t("不支持")}</option>
                        </select>
                        <span className={styles.setHint}>{visionHint}</span>
                      </label>
                      {detail && (
                        <div className={ui.setRow}>
                          <span className={ui.setNote}>{t("上游发现：{meta}", { meta: detailHint(detail) || "—" })}</span>
                          <button
                            type="button"
                            className={ui.btnGhost}
                            onClick={() => applyDetailToProfile(idx, pf.id.trim())}
                            title={t("用拉取发现值回填本模型端点、上限、档位与视觉能力")}
                          >
                            {t("采用发现值")}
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
            <section className={styles.provSec} aria-label={t("拉取发现")}>
              <div className={styles.provSecHead}>
                <h4 className={styles.provSecTitle}>{t("未添加的上游模型（{n}）", { n: missingDetails.length })}</h4>
                <button
                  type="button"
                  className={ui.btnGhost}
                  disabled={shownMissing.length === 0}
                  onClick={() => addManyProfiles(shownMissing.map(detailSeed))}
                  title={t("按当前筛选结果批量添加档案")}
                >
                  {t("全部添加（{n}）", { n: shownMissing.length })}
                </button>
                <input
                  className={`${ui.setInput} ${styles.provDiscoverSearch}`}
                  value={discoverQuery}
                  onChange={(e) => setDiscoverQuery(e.target.value)}
                  placeholder={t("筛选模型名…")}
                  aria-label={t("筛选上游模型")}
                />
              </div>
              {shownMissing.length === 0 ? (
                <p className={styles.setHint}>{t("没有匹配「{query}」的模型", { query: discoverQuery })}</p>
              ) : (
                <ul className={`${styles.setPicklist} ${styles.provDiscoverList}`}>
                  {shownMissing.map((d) => (
                    <li key={d.model} className={styles.setPickrow}>
                      <span className={styles.setPickname} title={d.displayName ? t("{name}（{model}）", { name: d.displayName, model: d.model }) : d.model}>
                        {d.displayName?.trim() ? d.displayName : d.model}
                      </span>
                      {detailHint(d) !== "" && (
                        <span
                          className={`${styles.setMeta} ${ui.setMono}`}
                          title={d.nativeEndpoints?.length ? t("{model} · 原生端点：{endpoints}", { model: d.model, endpoints: d.nativeEndpoints.join(", ") }) : d.model}
                        >
                          {[d.displayName?.trim() && d.displayName !== d.model ? d.model : "", detailHint(d)]
                            .filter((x) => x !== "")
                            .join(" · ")}
                        </span>
                      )}
                      <button
                        type="button"
                        className={ui.btnGhost}
                        title={t("添加 {model} 为档案", { model: d.model })}
                        onClick={() => addProfile(detailSeed(d))}
                      >
                        {t("+ 添加")}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}
        </div>

        {closeConfirm && (
          <div className={`${ui.setRow} ${styles.setDirtyConfirm} ${styles.provModalDiscardConfirm}`} role="alertdialog" aria-label={t("放弃修改确认")}>
            <span>{t("放弃修改？")}</span>
            <button type="button" className={ui.btnDanger} onClick={onConfirmClose}>
              {t("放弃")}
            </button>
            <button type="button" className={ui.btnGhost} autoFocus onClick={onCancelCloseConfirm}>
              {t("继续")}
            </button>
          </div>
        )}

        <div className={styles.provModalFoot}>
          {formError !== "" ? (
            <span className={`${ui.setError} ${styles.provFootError}`} role="alert">{formError}</span>
          ) : attempted && errors.length > 0 ? (
            <span className={`${ui.setError} ${styles.provFootError}`} role="alert">
              {t("还有 {n} 处要改：{first}", { n: errors.length, first: errors[0].message })}
            </span>
          ) : dirty ? (
            <span className={styles.setDirtyDot} role="status">{t("有未保存修改 · Ctrl/⌘+Enter 保存")}</span>
          ) : (
            <span className={styles.setHint}>{t("Ctrl/⌘+Enter 保存")}</span>
          )}
          <span className={styles.provFootActions}>
            <button type="button" className={ui.btnGhost} onClick={onClose}>
              {t("取消")}
            </button>
            <button type="button" className={ui.btnPrimary} disabled={saving} onClick={submit}>
              {saving ? t("保存中…") : isEditing ? t("保存修改") : t("创建供应商")}
            </button>
          </span>
        </div>
    </Dialog>
  );
}
