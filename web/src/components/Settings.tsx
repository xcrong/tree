// 设置页：左导航 + 右内容，只有已实现的页面才出现在这里。
// 通用（主题三态，入口自底栏搬来）/ 供应商（增删改/拉模型）/ 默认模型（主线程默认 + SubThread 工种默认）/ 工具（开关）/ MCP（只读）/ 归档（已归档 Thread 分组管理与取消归档）/ 软件更新 / 关于。
// 供应商与默认配置的状态机分别落在 useProvidersSettings / useDefaultsSettings，这里只做导航、脏确认与组合。

import { useCallback, useEffect, useState, type RefObject } from "react";
import { useDefaultsSettings } from "../hooks/useDefaultsSettings";
import { useProvidersSettings } from "../hooks/useProvidersSettings";
import type { Branch, ProviderInfo, Thread } from "../types";
import { Icon, type IconName } from "./icons";
import AboutSection from "./settings/AboutSection";
import ArchiveSection from "./settings/ArchiveSection";
import DefaultsSection from "./settings/DefaultsSection";
import McpSection from "./settings/McpSection";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import { splitKeySource } from "./settings/providerUtils";
import ToolsSection from "./settings/ToolsSection";
import UpdateSection from "./settings/UpdateSection";
import { setLocalePref, useLocalePref, useT, type LocalePref } from "../i18n";
import type { ThemeMode } from "../utils/theme";
import { ui } from "./primitives";

export type SettingsTab = "general" | "providers" | "subthreads" | "tools" | "mcp" | "archive" | "update" | "about";

/** App 遮罩点击守卫契约：无脏返回 true（App 照常卸载、Settings 不自关）；
 *  有脏弹行内放弃确认并返回 false（App 不卸载），确认放弃后走原关闭路径自关。 */
export interface SettingsCloseGuard {
  requestClose: () => boolean;
}

const NAV: SettingsTab[] = ["general", "providers", "subthreads", "tools", "mcp", "archive", "update", "about"];

/** 打开设置时的初始 tab：显式传入（如引导条跳设置）优先；缺省落「通用」，
 *  但尚无任何供应商时落「供应商」（新用户第一件事是配供应商）。 */
export function resolveSettingsInitialTab(initialTab: SettingsTab | undefined, providerCount: number): SettingsTab {
  return initialTab ?? (providerCount === 0 ? "providers" : "general");
}

const THEME_OPTIONS: { value: ThemeMode; icon: IconName }[] = [
  { value: "light", icon: "sun" },
  { value: "dark", icon: "moon" },
  { value: "system", icon: "monitor" },
];

// 语言偏好三项：zh/en 用各自母语名（不进译文表，任何 locale 下都显示原样），system 走 t() 静态 key。
const LANG_OPTIONS: { value: LocalePref; label: string }[] = [
  { value: "system", label: "跟随系统" },
  { value: "zh", label: "简体中文" },
  { value: "en", label: "English" },
];

export default function Settings({
  online,
  providers,
  onProvidersChange,
  currentSelection,
  switchDisabledReason,
  onSwitchModel,
  onClose,
  closeGuardRef,
  initialTab,
  branches,
  archivedThreads,
  allThreads,
  onUnarchive,
  onUnarchiveBranch,
}: {
  online: boolean;
  providers: ProviderInfo[];
  onProvidersChange: (ps: ProviderInfo[]) => void;
  /** 底栏当前派生选择（与右下角下拉同口径）：决定卡片模型的「使用中」高亮与同项禁点。 */
  currentSelection?: { provider: string; model: string };
  /** 子线程选中等不可切换原因：非空时模型标签全禁点并提示。 */
  switchDisabledReason?: string;
  /** 与底栏右下角相同的切换链（App 的 switchMainModel）：切快照+改当前 Thread 显式。
   *  返回 true=成功、string=失败时后端原文（弹窗内直显）、false=无原文失败。 */
  onSwitchModel: (providerId: string, model: string) => Promise<boolean | string>;
  onClose: () => void;
  /** App 遮罩点击守卫注册点（可选）：挂载注册 requestClose、卸载清 null；
   *  与内部「关闭」钮/Esc 共用同一守卫函数（有脏拦截、无脏放行不自关）。 */
  closeGuardRef?: RefObject<SettingsCloseGuard | null>;
  /** 打开时的初始 tab（缺省：有供应商落通用、无供应商落供应商，见 resolveSettingsInitialTab）。 */
  initialTab?: SettingsTab;
  /** 归档页数据：Branch 列表（分组顺序源）、已归档 Thread 与全量 Thread（孤儿 SubThread 父标题）。 */
  branches: Branch[];
  archivedThreads: Thread[];
  allThreads?: Thread[];
  /** 归档页取消归档：走 App 的归档链路（false=恢复）把 Thread 拉回侧栏。 */
  onUnarchive: (id: string) => void;
  /** 归档页取消归档 Branch：只恢复 Branch 自身（其下 Thread 保持归档）。 */
  onUnarchiveBranch: (id: string) => void;
}) {
  const [activeTab, setActiveTab] = useState<SettingsTab>(() => resolveSettingsInitialTab(initialTab, providers.length));
  const t = useT();
  const langPref = useLocalePref();
  const navLabel: Record<SettingsTab, string> = {
    general: t("通用"),
    providers: t("供应商"),
    subthreads: t("默认模型"),
    tools: t("工具"),
    mcp: t("MCP"),
    archive: t("归档"),
    update: t("软件更新"),
    about: t("关于"),
  };
  const themeLabel: Record<ThemeMode, string> = {
    light: t("浅色"),
    dark: t("深色"),
    system: t("跟随系统"),
  };
  const themeTitle: Record<ThemeMode, string> = {
    light: t("浅色（锁浅色）"),
    dark: t("深色（锁深色）"),
    system: t("跟随系统（跟随系统外观）"),
  };
  // 放弃确认汇合点：form=表单关闭/切tab（弹窗内行）、settings=默认模型脏时切tab/关设置（主区行）。
  const [discardFor, setDiscardFor] = useState<"form" | "settings" | null>(null);
  const [pendingTab, setPendingTab] = useState<SettingsTab | null>(null);
  const cancelDiscard = useCallback(() => {
    setDiscardFor(null);
    setPendingTab(null);
  }, []);

  const [providerQuery, setProviderQuery] = useState("");
  const ps = useProvidersSettings({
    online,
    existingProviderIds: providers.map((p) => p.id),
    onProvidersChange,
    currentSelection,
    switchDisabledReason,
    onSwitchModel,
    onClearDiscard: cancelDiscard,
    onRequestDiscardForm: () => setDiscardFor("form"),
  });
  const ds = useDefaultsSettings({ online });

  // 关设置守卫（内部「关闭」钮/Esc 与 App 遮罩经 closeGuardRef 共用同一函数）：
  // 有脏弹行内放弃确认并返回 false；无脏返回 true 且不自关——由调用方决定卸载
  // （内部路径调 onClose，遮罩路径走 App 的 onClose）。
  const guardedRequestCloseSettings = useCallback((): boolean => {
    if (ps.formOpen && ps.formDirty) {
      setDiscardFor("form");
      return false;
    }
    if (ds.defaultsDirty) {
      setDiscardFor("settings");
      return false;
    }
    return true;
  }, [ps.formOpen, ps.formDirty, ds.defaultsDirty]);

  const requestCloseSettings = useCallback(() => {
    if (guardedRequestCloseSettings()) onClose();
  }, [guardedRequestCloseSettings, onClose]);

  // 向 App 暴露遮罩守卫：守卫闭包随脏状态刷新后重注册，卸载清回 null 防遮罩点到已卸载实例。
  useEffect(() => {
    if (!closeGuardRef) return;
    closeGuardRef.current = { requestClose: guardedRequestCloseSettings };
    return () => {
      closeGuardRef.current = null;
    };
  }, [closeGuardRef, guardedRequestCloseSettings]);

  const { formOpen, formDirty, requestCloseForm } = ps;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // 原生下拉展开/输入法组合中不劫持 Esc（window keydown 直达会误关弹窗）。
      const el = e.target as HTMLElement | null;
      if (e.isComposing || e.keyCode === 229 || (el && (el.tagName === "SELECT" || el.tagName === "TEXTAREA"))) return;
      // Dialog 捕获阶段已先处理本拍 Esc（defaultPrevented 为其标记）：它调的
      // onRequestClose 已走守卫/表单脏确认——确认行本拍刚上膛则到此为止不重复关；
      // 确认行在按 Esc 之前已在时，Esc 语义是落「继续」侧取消确认，故在此补取消。
      if (e.defaultPrevented) {
        if (discardFor) cancelDiscard();
        return;
      }
      // 无 Dialog 处理时（兜底）：放弃确认行已在时 Esc 落「继续」侧取消确认，不直接丢弃修改。
      if (discardFor) {
        cancelDiscard();
      } else if (formOpen) {
        requestCloseForm();
      } else {
        requestCloseSettings();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [formOpen, onClose, discardFor, formDirty, ds.defaultsDirty, requestCloseForm, requestCloseSettings, cancelDiscard]);

  const confirmDiscard = () => {
    const tab = pendingTab;
    const kind = discardFor;
    if (kind === "form") {
      ps.discardForm();
    } else if (kind === "settings") {
      ds.discardDefaults();
    }
    cancelDiscard();
    if (tab) {
      setActiveTab(tab);
    } else if (kind === "settings") {
      onClose();
    }
  };

  const requestTabChange = (tab: SettingsTab) => {
    if (tab === activeTab) return;
    if (ps.formOpen && ps.formDirty) {
      setPendingTab(tab);
      setDiscardFor("form");
      return;
    }
    if (activeTab === "subthreads" && ds.defaultsDirty) {
      setPendingTab(tab);
      setDiscardFor("settings");
      return;
    }
    setActiveTab(tab);
  };

  const editingSecretNote = (() => {
    const editingProvider = ps.editingId !== null ? providers.find((p) => p.id === ps.editingId) : undefined;
    return splitKeySource(editingProvider?.keySource).secretNote;
  })();
  const isEditing = ps.editingId !== null;

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-4">
      <div className="flex h-full min-h-0 min-w-0 flex-1 max-[720px]:flex-col">
        <aside className="mr-4 flex w-[210px] min-w-0 shrink-0 flex-col gap-2 border-r border-line pr-3 max-[720px]:mr-0 max-[720px]:mb-2 max-[720px]:w-full max-[720px]:border-r-0 max-[720px]:border-b max-[720px]:pr-0 max-[720px]:pb-2" aria-label={t("设置导航")}>
          <nav className="flex min-h-0 flex-1 flex-col gap-[2px] overflow-y-auto">
            {NAV.map((id) => (
              <button
                key={id}
                aria-current={activeTab === id ? "true" : undefined}
                className={`cursor-pointer truncate rounded-md border-none px-2 py-[6px] text-left text-sm ${activeTab === id ? "bg-badge font-semibold text-ink" : "bg-transparent text-dim hover:bg-accent-soft hover:text-ink"}`}
                onClick={() => requestTabChange(id)}
              >
                {navLabel[id]}
                {((id === "providers" && ps.formOpen && ps.formDirty) ||
                  (id === "subthreads" && ds.defaultsDirty)) && (
                  <span className="ml-1 inline-block size-[6px] rounded-full bg-warn align-middle" role="img" aria-label={t("有未保存修改")} />
                )}
              </button>
            ))}
          </nav>
          <div className="flex flex-col gap-2 pt-2">
            <button className={`${ui.btn} ${ui.isGhost} w-full`} onClick={requestCloseSettings}>{t("关闭")}</button>
          </div>
        </aside>
        <div className="min-w-0 flex-1 overflow-y-auto pr-[2px]">
          {!online && <div className={ui.setError}>{t("后端不可达")}</div>}
          {discardFor === "settings" && (
            <div className={`${ui.setRow} rounded-md border border-warn bg-panel px-3 py-2 text-xs leading-normal text-ink`} role="alertdialog" aria-label={t("放弃修改确认")}>
              <span>{t("放弃修改？")}</span>
              <button type="button" className={`${ui.btn} ${ui.isDanger}`} onClick={confirmDiscard}>
                {t("放弃")}
              </button>
              <button type="button" className={`${ui.btn} ${ui.isGhost}`} autoFocus onClick={cancelDiscard}>
                {t("继续")}
              </button>
            </div>
          )}
          {activeTab === "providers" && (
            <section className={ui.setSection} aria-label={t("供应商列表")}>
              <div className={ui.setSectionHead}>
                <h3 className={ui.setH}>{t("供应商")}</h3>
                {!ps.formOpen && (
                  <button className={`${ui.btn} ${ui.isPrimary}`} onClick={ps.openCreate}>
                    {t("新建供应商")}
                  </button>
                )}
              </div>
              {providers.length > 3 && (
                <input
                  className={`${ui.setInput} max-w-[280px]!`}
                  value={providerQuery}
                  onChange={(e) => setProviderQuery(e.target.value)}
                  placeholder={t("搜索供应商 / 模型…")}
                  aria-label={t("搜索供应商")}
                />
              )}
              {ps.savedNotice !== "" && (
                <div className="text-xs text-ok" role="status">{ps.savedNotice}</div>
              )}
              {ps.listError !== "" && <div className={ui.setError} role="alert">{ps.listError}</div>}
              {ps.switchError !== "" && (
                <div className={ui.setError} role="alert">
                  {ps.switchError}
                </div>
              )}
              {providers.length === 0 ? (
                <div className={ui.setEmpty}>
                  {t("还没有供应商，新建一个开始")}
                  {!ps.formOpen && (
                    <button className={`${ui.btn} ${ui.isPrimary}`} onClick={ps.openCreate}>
                      {t("新建供应商")}
                    </button>
                  )}
                </div>
              ) : (
                <div className={ui.setList}>
                  {providers
                    .filter((p) => {
                      const q = providerQuery.trim().toLowerCase();
                      if (q === "") return true;
                      return (
                        p.id.toLowerCase().includes(q) ||
                        (p.baseUrl ?? "").toLowerCase().includes(q) ||
                        (p.modelProfiles ?? []).some((pr) => pr.id.toLowerCase().includes(q))
                      );
                    })
                    .map((p) => (
                    <ProviderCard
                      key={p.id}
                      p={p}
                      fetched={ps.modelsMap[p.id]}
                      loading={!!ps.modelsLoading[p.id]}
                      merr={ps.modelsError[p.id] || ""}
                      stale={!!ps.modelsStale[p.id]}
                      busy={!!ps.modelBusy[p.id]}
                      sel={ps.pickSel[p.id] ?? []}
                      removed={ps.removedSel[p.id] ?? []}
                      armed={ps.deleteArmed === p.id}
                      deletingId={ps.deletingId}
                      onEdit={ps.openEdit}
                      onFetchModels={(pp) => void ps.handleFetchModels(pp)}
                      onDelete={(pp) => void ps.handleDelete(pp)}
                      onArmCancel={() => ps.setDeleteArmed(null)}
                      onTogglePick={ps.togglePick}
                      onSetPickSelection={ps.setPickSelection}
                      onToggleRemoved={ps.toggleRemoved}
                      onSyncModels={(pp, removed) => void ps.handleSyncModels(pp, removed)}
                      onSwitchModel={(pp, m) => void ps.handleSwitchModel(pp, m)}
                      currentSelection={currentSelection}
                      switchDisabledReason={switchDisabledReason}
                      switchingKey={ps.switchingKey}
                      onDuplicate={ps.openDuplicate}
                    />
                    ))}
                  {providerQuery.trim() !== "" &&
                    !providers.some((p) => {
                      const q = providerQuery.trim().toLowerCase();
                      return p.id.toLowerCase().includes(q) || (p.baseUrl ?? "").toLowerCase().includes(q) ||
                        (p.modelProfiles ?? []).some((pr) => pr.id.toLowerCase().includes(q));
                    }) && <div className={ui.setEmpty}>{t("没有匹配「{query}」的供应商", { query: providerQuery.trim() })}</div>}
                </div>
              )}
              {ps.formOpen && (
                <ProviderForm
                  form={ps.form}
                  setForm={ps.setForm}
                  keyTab={ps.keyTab}
                  setKeyTab={ps.setKeyTab}
                  isEditing={isEditing}
                  editingId={ps.editingId}
                  saving={ps.saving}
                  formError={ps.formError}
                  fetchedDetails={ps.editingId !== null ? ps.modelsMap[ps.editingId]?.details : undefined}
                  preview={ps.formPreview}
                  previewLoading={ps.formPreviewLoading}
                  previewError={ps.formPreviewError}
                  onFetchPreview={() => void ps.handlePreviewFetch()}
                  editingSecretNote={editingSecretNote}
                  existingIds={providers.map((p) => p.id)}
                  dirty={ps.formDirty}
                  onSubmit={() => void ps.handleSubmit()}
                  onClose={ps.requestCloseForm}
                  closeConfirm={discardFor === "form"}
                  onConfirmClose={confirmDiscard}
                  onCancelCloseConfirm={cancelDiscard}
                />
              )}
            </section>
          )}
          {activeTab === "subthreads" && (
            <DefaultsSection
              defaults={ds.defaults}
              defaultsError={ds.defaultsError}
              defaultsSaving={ds.defaultsSaving}
              savedTick={ds.savedTick}
              providers={providers}
              onSetMasterDefault={ds.setMasterDefault}
              onSetKindDefault={ds.setKindDefault}
              onSave={() => void ds.handleSaveDefaults()}
              onDiscard={ds.discardDefaults}
              onGoProviders={() => setActiveTab("providers")}
              savedDefaults={ds.defaultsBaseline}
              onDirtyChange={ds.setDefaultsDirty}
            />
          )}
          {activeTab === "archive" && (
            <ArchiveSection
              branches={branches}
              archivedThreads={archivedThreads}
              allThreads={allThreads}
              onUnarchive={onUnarchive}
              onUnarchiveBranch={onUnarchiveBranch}
            />
          )}
          {activeTab === "update" && <UpdateSection online={online} />}
          {activeTab === "mcp" && <McpSection online={online} />}
          {activeTab === "tools" && <ToolsSection online={online} />}
          {activeTab === "general" && (
            <>
              <section className={ui.setSection} aria-label={t("通用")}>
                <div className="flex flex-col gap-3">
                  <h3 className={ui.setH}>{t("语言")}</h3>
                  <div className="grid grid-cols-[repeat(3,minmax(0,1fr))] gap-3 max-[720px]:grid-cols-1" role="radiogroup" aria-label={t("语言")}>
                    {LANG_OPTIONS.map((o) => (
                      <button
                        key={o.value}
                        type="button"
                        role="radio"
                        aria-checked={langPref === o.value}
                        className={`flex min-w-0 cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border px-2 py-4 text-md leading-normal text-ink transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:border-accent ${langPref === o.value ? "border-badge bg-badge hover:border-badge" : "border-line bg-transparent"}`}
                        onClick={() => setLocalePref(o.value)}
                      >
                        <span>{o.value === "system" ? t("跟随系统") : o.label}</span>
                      </button>
                    ))}
                  </div>
                  <p className={ui.setNote}>
                    {t("默认跟随浏览器语言，可在这里固定为某一种。切换后界面立即生效。")}
                  </p>
                </div>
                <div className="flex flex-col gap-3">
                  <h3 className={ui.setH}>{t("主题")}</h3>
                  <div className="grid grid-cols-[repeat(3,minmax(0,1fr))] gap-3 max-[720px]:grid-cols-1" role="radiogroup" aria-label={t("主题")}>
                    {THEME_OPTIONS.map(({ value, icon }) => (
                      <button
                        key={value}
                        type="button"
                        role="radio"
                        aria-checked={ds.theme === value}
                        className={`flex min-w-0 cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border px-2 py-4 text-md leading-normal text-ink transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:border-accent ${ds.theme === value ? "border-badge bg-badge hover:border-badge" : "border-line bg-transparent"}`}
                        onClick={() => ds.handleThemeChange(value)}
                        title={themeTitle[value]}
                      >
                        <Icon name={icon} size={20} strokeWidth={1.8} />
                        <span>{themeLabel[value]}</span>
                      </button>
                    ))}
                  </div>
                  <p className={ui.setNote}>{t("跟随系统时随系统外观切换，无需 JS 监听。")}</p>
                </div>
                <div className="flex flex-col gap-2 border-t border-line pt-4">
                  <h3 className={ui.setH}>{t("续跑")}</h3>
                  <label className={`flex min-w-0 items-start gap-2 ${!online || !ds.defaults || ds.defaultsSaving ? "cursor-default opacity-60" : "cursor-pointer"}`}>
                    <input
                      className="mt-[2px] size-4 shrink-0 accent-[var(--tree-accent)]"
                      type="checkbox"
                      checked={!!ds.defaults?.llmJudgeContinue}
                      disabled={!online || !ds.defaults || ds.defaultsSaving}
                      onChange={(e) => void ds.handleLLMJudgeToggle(e.target.checked)}
                      aria-label={t("LLM 判定未完工续跑")}
                    />
                    <span className="flex min-w-0 flex-col gap-[2px]">
                      <span className="text-sm text-ink">{t("LLM 判定未完工续跑（实验性）")}</span>
                      <span className={ui.setNote}>
                        {t("默认关闭。关闭时只按确定性信号续跑（冒号结尾、输出截断、空正文、未知工具提示）；打开后模型零工具调用收尾时还会额外用本 turn 同款模型判断是否烂尾并自动续跑，每轮多一次模型调用，仅在需要时手动打开。")}
                      </span>
                    </span>
                  </label>
                  {ds.defaultsError !== "" && <div className={ui.setError}>{ds.defaultsError}</div>}
                </div>
                <div className="flex flex-col gap-2 border-t border-line pt-4">
                  <h3 className={ui.setH}>{t("思考强度")}</h3>
                  <label className={`flex min-w-0 items-start gap-2 ${!online || !ds.defaults || ds.defaultsSaving ? "cursor-default opacity-60" : "cursor-pointer"}`}>
                    <input
                      className="mt-[2px] size-4 shrink-0 accent-[var(--tree-accent)]"
                      type="checkbox"
                      checked={!!ds.defaults?.autoThinkingEffort}
                      disabled={!online || !ds.defaults || ds.defaultsSaving}
                      onChange={(e) => void ds.handleAutoThinkingEffortToggle(e.target.checked)}
                      aria-label={t("每 turn 自动判定思考强度")}
                    />
                    <span className="flex min-w-0 flex-col gap-[2px]">
                      <span className="text-sm text-ink">{t("每 turn 自动判定思考强度")}</span>
                      <span className={ui.setNote}>
                        {t("默认关闭。开启后每 turn 开始时用 worker 模型按最后一条用户消息自动判定本轮思考强度，并覆盖底栏所选档位（不改底栏设置）；每 turn 多一次判官模型调用，仅本 turn 生效。")}
                      </span>
                    </span>
                  </label>
                </div>
                <div className="flex flex-col gap-2 border-t border-line pt-4">
                  <h3 className={ui.setH}>{t("自动重试")}</h3>
                  <label className={`flex min-w-0 items-start gap-2 ${!online || !ds.defaults || ds.defaultsSaving ? "cursor-default opacity-60" : "cursor-pointer"}`}>
                    <input
                      className="mt-[2px] size-4 shrink-0 accent-[var(--tree-accent)]"
                      type="checkbox"
                      checked={ds.defaults?.retryEnabled !== false}
                      disabled={!online || !ds.defaults || ds.defaultsSaving}
                      onChange={(e) => void ds.handleRetryToggle(e.target.checked)}
                      aria-label={t("自动重试可恢复错误")}
                    />
                    <span className="flex min-w-0 flex-col gap-[2px]">
                      <span className="text-sm text-ink">{t("自动重试可恢复错误")}</span>
                      <span className={ui.setNote}>
                        {t("默认开启。API 调用遇到可恢复错误（断网、超时、限流、5xx）时按指数退避自动重试，最多 20 次、单次等待封顶 8 秒，遵循服务端 Retry-After 且超上限直接失败；重试期间底栏显示进度，可随时停止。次数与等待可在 config.toml 的 [defaults] 调整。")}
                      </span>
                    </span>
                  </label>
                </div>
              </section>
            </>
          )}
          {activeTab === "about" && <AboutSection online={online} />}
        </div>
      </div>
    </div>
  );
}
