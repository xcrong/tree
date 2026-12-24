// 设置页：左导航 + 右内容，只有已实现的页面才出现在这里。
// 通用（主题三态，入口自底栏搬来）/ 供应商（增删改/拉模型）/ 默认模型（主线程默认 + SubThread 工种默认）/ MCP（只读）/ 软件更新。
// 供应商与默认配置的状态机分别落在 useProvidersSettings / useDefaultsSettings，这里只做导航、脏确认与组合。

import { useCallback, useEffect, useState, type RefObject } from "react";
import { useDefaultsSettings } from "../hooks/useDefaultsSettings";
import { useProvidersSettings } from "../hooks/useProvidersSettings";
import type { ProviderInfo } from "../types";
import { Icon, type IconName } from "./icons";
import AboutSection from "./settings/AboutSection";
import DefaultsSection from "./settings/DefaultsSection";
import McpSection from "./settings/McpSection";
import ProviderCard from "./settings/ProviderCard";
import ProviderForm from "./settings/ProviderForm";
import { splitKeySource } from "./settings/providerUtils";
import UpdateSection from "./settings/UpdateSection";
import type { ThemeMode } from "../utils/theme";

export type SettingsTab = "general" | "providers" | "subthreads" | "mcp" | "update";

/** App 遮罩点击守卫契约：无脏返回 true（App 照常卸载、Settings 不自关）；
 *  有脏弹行内放弃确认并返回 false（App 不卸载），确认放弃后走原关闭路径自关。 */
export interface SettingsCloseGuard {
  requestClose: () => boolean;
}

const NAV_TOP: { id: SettingsTab; label: string }[] = [{ id: "general", label: "通用" }];

const NAV_AGENTS: { id: SettingsTab; label: string }[] = [
  { id: "providers", label: "供应商" },
  { id: "subthreads", label: "默认模型" },
  { id: "mcp", label: "MCP" },
];

// 系统区：软件更新（在线更新 / 回滚，不走 Agents 组）。
const NAV_SYS: { id: SettingsTab; label: string }[] = [{ id: "update", label: "软件更新" }];

const THEME_OPTIONS: { value: ThemeMode; label: string; icon: IconName }[] = [
  { value: "light", label: "浅色", icon: "sun" },
  { value: "dark", label: "深色", icon: "moon" },
  { value: "system", label: "跟随系统", icon: "monitor" },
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
  /** 打开时的初始 tab（缺省 providers）。 */
  initialTab?: SettingsTab;
}) {
  const [activeTab, setActiveTab] = useState<SettingsTab>(initialTab ?? "providers");
  // 放弃确认汇合点：form=表单关闭/切tab（弹窗内行）、settings=默认模型脏时切tab/关设置（主区行）。
  const [discardFor, setDiscardFor] = useState<"form" | "settings" | null>(null);
  const [pendingTab, setPendingTab] = useState<SettingsTab | null>(null);
  const cancelDiscard = useCallback(() => {
    setDiscardFor(null);
    setPendingTab(null);
  }, []);

  const ps = useProvidersSettings({
    online,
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
      const t = e.target as HTMLElement | null;
      if (e.isComposing || e.keyCode === 229 || (t && (t.tagName === "SELECT" || t.tagName === "TEXTAREA"))) return;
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

  const topNav = NAV_TOP;
  const agentNav = NAV_AGENTS;
  const sysNav = NAV_SYS;

  return (
    <div className="set-wrap">
      <div className="set-delta-layout">
        <aside className="set-delta-side" aria-label="设置导航">
          <nav className="set-delta-nav">
            {topNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
            {agentNav.length > 0 && <div className="set-delta-group">智能体</div>}
            {agentNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
            {sysNav.length > 0 && <div className="set-delta-group">系统</div>}
            {sysNav.map((x) => (
              <button
                key={x.id}
                aria-current={activeTab === x.id ? "true" : undefined}
                className={`set-delta-item${activeTab === x.id ? " is-active" : ""}`}
                onClick={() => requestTabChange(x.id)}
              >
                {x.label}
              </button>
            ))}
          </nav>
          <div className="set-delta-foot">
            <button className="btn is-ghost set-delta-footbtn" onClick={requestCloseSettings}>关闭</button>
          </div>
        </aside>
        <div className="set-delta-main">
          {!online && <div className="set-error">后端不可达</div>}
          {discardFor === "settings" && (
            <div className="set-row set-dirty-confirm" role="alertdialog" aria-label="放弃修改确认">
              <span>放弃修改？</span>
              <button type="button" className="btn is-danger" onClick={confirmDiscard}>
                放弃
              </button>
              <button type="button" className="btn is-ghost" autoFocus onClick={cancelDiscard}>
                继续
              </button>
            </div>
          )}
          {activeTab === "providers" && (
            <section className="set-section" aria-label="供应商列表">
              <div className="set-section-head">
                <h3 className="set-h">供应商</h3>
                {!ps.formOpen && (
                  <button className="btn is-primary" onClick={ps.openCreate}>
                    新建供应商
                  </button>
                )}
              </div>
              {ps.listError !== "" && <div className="set-error">{ps.listError}</div>}
              {ps.switchError !== "" && (
                <div className="set-error" role="alert">
                  {ps.switchError}
                </div>
              )}
              {providers.length === 0 ? (
                <div className="set-empty">
                  还没有供应商，新建一个开始
                  {!ps.formOpen && (
                    <button className="btn is-primary" onClick={ps.openCreate}>
                      新建供应商
                    </button>
                  )}
                </div>
              ) : (
                <div className="set-list">
                  {providers.map((p) => (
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
                    />
                  ))}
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
              savedDefaults={ds.defaultsBaseline}
              onDirtyChange={ds.setDefaultsDirty}
            />
          )}
          {activeTab === "update" && <UpdateSection online={online} />}
          {activeTab === "mcp" && <McpSection online={online} />}
          {activeTab === "general" && (
            <>
              <section className="set-section" aria-label="通用">
                <div className="set-theme-block">
                  <h3 className="set-h">主题</h3>
                  <div className="set-theme-cards" role="radiogroup" aria-label="主题">
                    {THEME_OPTIONS.map(({ value, label, icon }) => (
                      <button
                        key={value}
                        type="button"
                        role="radio"
                        aria-checked={ds.theme === value}
                        className={`set-theme-card${ds.theme === value ? " is-active" : ""}`}
                        onClick={() => ds.handleThemeChange(value)}
                        title={`${label}（${value === "system" ? "跟随系统外观" : value === "light" ? "锁浅色" : "锁深色"}）`}
                      >
                        <Icon name={icon} size={20} strokeWidth={1.8} />
                        <span>{label}</span>
                      </button>
                    ))}
                  </div>
                  <p className="set-note">跟随系统时随系统外观切换，无需 JS 监听。</p>
                </div>
                <div className="set-general-block">
                  <h3 className="set-h">续跑</h3>
                  <label className={`set-toggle-row${!online || !ds.defaults || ds.defaultsSaving ? " is-disabled" : ""}`}>
                    <input
                      type="checkbox"
                      checked={!!ds.defaults?.llmJudgeContinue}
                      disabled={!online || !ds.defaults || ds.defaultsSaving}
                      onChange={(e) => void ds.handleLLMJudgeToggle(e.target.checked)}
                      aria-label="LLM 判定未完工续跑"
                    />
                    <span className="set-toggle-text">
                      <span className="set-toggle-title">LLM 判定未完工续跑（实验性）</span>
                      <span className="set-note">
                        默认关闭。关闭时只按确定性信号续跑（冒号结尾、输出截断、空正文、未知工具提示）；打开后模型零工具调用收尾时还会额外用本 turn
                        同款模型判断是否烂尾并自动续跑，每轮多一次模型调用，仅在需要时手动打开。
                      </span>
                    </span>
                  </label>
                  {ds.defaultsError !== "" && <div className="set-error">{ds.defaultsError}</div>}
                </div>
              </section>
              <AboutSection />
            </>
          )}
        </div>
      </div>
    </div>
  );
}
