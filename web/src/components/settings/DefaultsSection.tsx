import { useEffect } from "react";
import type { DefaultsInfo, ProviderInfo, ThreadKind } from "../../types";
import { modelThinkingOptions, resolveThinkingEffort, useValidEfforts } from "../../thinking";
import { buildCombos, comboValue, parseCombo, withComboFallback } from "../../utils/providerCombos";
import { stableStringify } from "../../utils/stableStringify";
import { useT } from "../../i18n";
import { KINDS } from "./providerUtils";
import styles from "./settings.module.css";
import ui from "../ui.module.css";

// 默认模型页：配主线程默认（仅影响新建 Thread）与 SubThread 工种默认。
// 工种默认留空=跟随父级（继承父 Thread 显式绑定，父空则跟创建时的主线程默认）。
export default function DefaultsSection({
  defaults,
  defaultsError,
  defaultsSaving,
  savedTick,
  providers,
  onSetMasterDefault,
  onSetKindDefault,
  onSave,
  savedDefaults,
  onDirtyChange,
}: {
  defaults: DefaultsInfo | null;
  defaultsError: string;
  defaultsSaving: boolean;
  savedTick: boolean;
  providers: ProviderInfo[];
  onSetMasterDefault: (patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) => void;
  onSetKindDefault: (kind: ThreadKind, patch: Partial<{ provider: string; model: string; thinkingEffort: string }>) => void;
  onSave: () => void;
  /** 最近加载/保存成功的基线（缺省则不报脏）；与 defaults 不一致即未保存修改。 */
  savedDefaults?: DefaultsInfo | null;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const t = useT();
  const kindMeta: Record<ThreadKind, { title: string; desc: string }> = {
    worker: { title: t("Worker（执行）"), desc: t("改代码") },
    explorer: { title: t("Explorer（调研）"), desc: t("检索与探索") },
    reviewer: { title: t("Reviewer（评审）"), desc: t("审查代码") },
  };
  const isDirty =
    savedDefaults !== undefined && stableStringify(defaults) !== stableStringify(savedDefaults);
  useEffect(() => {
    onDirtyChange?.(isDirty);
  }, [isDirty, onDirtyChange]);
  const validLevels = useValidEfforts();
  const combos = buildCombos(providers);
  const allOptions = (provider: string, model: string) => withComboFallback(combos, provider, model);
  return (
    <div>
      <h2 className={styles.setTitle}>{t("默认模型")}</h2>
      <p className={ui.setNote}>{t("主线程默认只影响新建 Thread；底栏改的是当时所在 Thread 的模型；工种默认留空=跟随父级。")}</p>
      {defaultsError !== "" && <div className={ui.setError}>{defaultsError}</div>}
      {!defaults ? (
        <div className={ui.setEmpty}>{t("暂无默认配置")}</div>
      ) : (
        <div>
          {(() => {
            const master = defaults.master ?? {};
            const opts = allOptions(master.provider || "", master.model || "");
            const val = (master.provider || master.model)
              ? comboValue(combos, master.provider || "", master.model || "")
              : "";
            // 档位跟所选主线程模型的档案走，不设「默认档位」空项：空值/档案外值按档案默认档显式展示。
            const effortOptions = modelThinkingOptions(
              providers,
              master.provider || "",
              master.model || "",
              validLevels,
            );
            const effort = resolveThinkingEffort(effortOptions, master.thinkingEffort ?? "");
            return (
              <div className={styles.setProfileRow}>
                <div className={styles.setProfileMeta}>
                  <div className={styles.setProfileTitle}>{t("主线程（Master）")}</div>
                  <div className={ui.setNote}>{t("仅新建 Thread 使用，底栏切换不改此默认")}</div>
                </div>
                <div className={styles.setProfileSelects}>
                  <select
                    className={`${ui.setInput} ${styles.setProfileSelect}`}
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) return;
                      const { provider, model } = parseCombo(raw);
                      onSetMasterDefault({ provider, model });
                    }}
                    title={t("Master 供应商 / 模型")}
                    aria-label={t("Master 供应商 / 模型")}
                  >
                    {opts.length === 0 && <option value="" disabled>{t("暂无可选模型")}</option>}
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  <select
                    className={`${ui.setInput} ${styles.setProfileSelect} ${styles.setProfileThinking}`}
                    value={effort}
                    onChange={(e) => onSetMasterDefault({ thinkingEffort: e.target.value })}
                    title={t("Master 思考强度")}
                    aria-label={t("Master 思考强度")}
                  >
                    {effortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            );
          })()}
          <h3 className={ui.setH}>{t("工种默认")}</h3>
          {KINDS.map((k) => {
            const kd = defaults.kinds?.[k] ?? { provider: "", model: "" };
            const opts = allOptions(kd.provider || "", kd.model || "");
            const val = (kd.provider || kd.model) ? comboValue(combos, kd.provider || "", kd.model || "") : "";
            const meta = kindMeta[k];
            const effort = kd.thinkingEffort ?? "";
            // 档位跟所选工种模型的档案走（未选 provider/model 回落后端下发档位表），首项「跟随父级」=继承父 Thread 显式强度。
            const effortOptions = [
              { value: "", label: t("跟随父级") },
              ...modelThinkingOptions(providers, kd.provider || "", kd.model || "", validLevels),
            ];
            const shownEffortOptions = effortOptions.some((o) => o.value === effort)
              ? effortOptions
              : [{ value: effort, label: effort }, ...effortOptions];
            return (
              <div className={styles.setProfileRow} key={k}>
                <div className={styles.setProfileMeta}>
                  <div className={styles.setProfileTitle}>{meta.title}</div>
                  <div className={ui.setNote}>{meta.desc}</div>
                </div>
                <div className={styles.setProfileSelects}>
                  <select
                    className={`${ui.setInput} ${styles.setProfileSelect}`}
                    value={val}
                    onChange={(e) => {
                      const raw = e.target.value;
                      if (!raw) {
                        onSetKindDefault(k, { provider: "", model: "" });
                        return;
                      }
                      const { provider, model } = parseCombo(raw);
                      onSetKindDefault(k, { provider, model });
                    }}
                    title={t("{kind} 供应商 / 模型", { kind: k })}
                    aria-label={t("{kind} 供应商 / 模型", { kind: k })}
                  >
                    <option value="">{t("跟随父级")}</option>
                    {opts.map((c) => (
                      <option key={c.value} value={c.value}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                  <select
                    className={`${ui.setInput} ${styles.setProfileSelect} ${styles.setProfileThinking}`}
                    value={effort}
                    onChange={(e) => onSetKindDefault(k, { thinkingEffort: e.target.value })}
                    title={t("{kind} 思考强度（空=跟随父级）", { kind: k })}
                    aria-label={t("{kind} 思考强度", { kind: k })}
                  >
                    {shownEffortOptions.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            );
          })}
        </div>
      )}
      <div className={`${ui.setRow} ${styles.setFoot}`}>
        <button className={ui.btnPrimary} disabled={defaultsSaving || !defaults} onClick={onSave}>
          {defaultsSaving ? t("保存中…") : t("保存")}
        </button>
        {savedTick && (
          <span className={styles.setSaved} role="status">
            {t("已保存")}
          </span>
        )}
      </div>
    </div>
  );
}
