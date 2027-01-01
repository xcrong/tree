// App 主区的展示块外移（移动模型下拉、空态视图、终端区、右屏、设置弹窗）：
// 只做展示与转发，状态与回调仍归 App 单点管理；从 App.tsx 拆出以守单文件 1000 行红线。
import { Suspense, lazy, useMemo, type ChangeEvent, type RefObject } from "react";
import Dialog from "./Dialog";
import PixelTree from "./PixelTree";
import type { SettingsCloseGuard, SettingsTab } from "./Settings";
import type { Branch, ProviderInfo, StatusInfo, Thread } from "../types";
import { useT } from "../i18n";
import { buildCombos, comboValue, parseCombo } from "../utils/providerCombos";
import { ui } from "./primitives";
import { shell } from "./shellClasses";

// 重组件懒加载：设置/终端（xterm）/右侧面板拆出首屏包，首次打开才拉 chunk；
// 挂载语义不变——已挂载实例的显隐/卸载仍由各处原渲染条件管，Suspense 只在首次挂载 suspend 时出 fallback。
const SettingsLazy = lazy(() => import("./Settings"));
const TerminalView = lazy(() => import("./TerminalView"));
const RightTerminalPanel = lazy(() => import("./RightTerminalPanel"));
// clamp 不随面板静态导入：静态 import 同模块会把面板（及传递的 xterm）留在首屏包，懒加载失效。
// 数字与 RightTerminalPanel 的 DEFAULT/MIN/MAX（440/320/640）同口径，面板文件仍是该组常量唯一出处。
export function clampRightPanelWidth(w: number): number {
  if (!Number.isFinite(w) || w <= 0) return 440;
  return Math.min(640, Math.max(320, Math.round(w)));
}
export function LazyFallback() {
  const t = useT();
  return (
    <div className={shell.brandEmpty} role="status">
      <span className={shell.brandEmptyTree}><PixelTree kind="sapling" scale={1.6} growth /></span>
      <span>{t("加载中…")}</span>
    </div>
  );
}

/** 选中 Thread 的直属子任务汇总（running/failed 计数）：纯计算下沉，App 侧 useMemo 包一层即可。 */
export function computeSubSummary(threads: Thread[], selectedThreadId: string): { running: number; failed: number } | null {
  if (!selectedThreadId) return null;
  let running = 0;
  let failed = 0;
  for (const t of threads) {
    if (t.parentThreadId !== selectedThreadId) continue;
    if (t.status === "running") running += 1;
    else if (t.status === "failed") failed += 1;
  }
  return { running, failed };
}

/** 移动端顶栏紧凑模型下拉：≤720px 底栏 .status-right 整段隐藏，故顶栏补此入口（容器 .mobile-topbar 桌面 display:none）。
 *  组合与取值和底栏同源（buildCombos/comboValue/parseCombo）；只放模型主项，思考强度仍只在桌面底栏。 */
export function MobileModelSelect({
  providers,
  status,
  isSubSelected,
  onStatusChange,
}: {
  providers: ProviderInfo[];
  status: StatusInfo;
  isSubSelected: boolean;
  onStatusChange: (next: StatusInfo) => void;
}) {
  const t = useT();
  // t 进依赖：默认档 label 是译文，切语言时要重算。
  const combos = useMemo(
    () => buildCombos(providers, { providerId: status.provider, model: status.model }),
    // oxlint-disable-next-line react/exhaustive-deps -- t 经 buildCombos 间接读（默认档 label 是译文），切语言需重算
    [providers, status.provider, status.model, t],
  );
  const value = useMemo(
    () => comboValue(combos, status.provider, status.model ?? ""),
    [combos, status.provider, status.model],
  );
  const handleChange = (e: ChangeEvent<HTMLSelectElement>) => {
    const raw = e.target.value;
    if (!raw) return;
    const { provider: providerId, model } = parseCombo(raw);
    onStatusChange({ ...status, provider: providerId, model });
  };
  return (
    <select
      className={shell.mobileModelSelect}
      value={value}
      onChange={handleChange}
      disabled={providers.length === 0 || isSubSelected}
      aria-label={t("供应商 / 模型")}
      title={isSubSelected ? t("SubThread 模型请在设置的「默认模型」配，底栏只改 Thread") : t("供应商 / 模型（只改当前 Thread 的模型；默认模型在设置页配）")}
    >
      {(providers.length === 0 || value === "") && (
        <option key="" value="">
          —
        </option>
      )}
      {combos.map((c) => (
        <option key={c.value} value={c.value}>
          {c.label}
        </option>
      ))}
    </select>
  );
}

/** Thread 主区三态空视图：加载中 / 后端不可达 / 真空库（判定在 App，渲染在此）。 */
export function ThreadMainEmpty({
  kind,
  onCreateBranch,
  onRetry,
  hasProvider = true,
  onOpenSettings,
}: {
  kind: "loading" | "failed" | "empty";
  onCreateBranch: () => void;
  onRetry?: () => void;
  /** 未配 provider 时三步引导第一步直达设置（不让新用户建完 Branch 才发现发不了消息） */
  hasProvider?: boolean;
  onOpenSettings?: () => void;
}) {
  const t = useT();
  if (kind === "loading") return <LazyFallback />;
  if (kind === "failed") {
    return (
      <div className={shell.brandEmpty} role="alert">
        <span className={shell.brandEmptyTree}><PixelTree kind="oak" state="bare" scale={1.4} /></span>
        <span>{t("后端不可达，检查服务是否启动")}</span>
        {onRetry && (
          <div className={ui.setRow} style={{ marginTop: 8 }}>
            <button type="button" className={ui.btnPrimary} onClick={onRetry}>
              {t("重试连接")}
            </button>
          </div>
        )}
      </div>
    );
  }
  return (
    <div className={shell.brandHero}>
      <span className={shell.brandEmptyTree}><PixelTree kind="oak" scale={3} /></span>
      <p className={shell.brandHeroSlogan}>{t("一个对话框，调度一支 agent 队伍")}</p>
      <p className={shell.brandHeroSub}>{t("树的形态即状态")}</p>
      <ol className={shell.brandHeroSteps}>
        <li>{t("1. 配模型")}</li>
        <li>{t("2. 建 Branch")}</li>
        <li>{t("3. 发第一条")}</li>
      </ol>
      <div className={shell.brandHeroActions}>
        {!hasProvider && onOpenSettings && (
          <button className={ui.btnPrimary} onClick={onOpenSettings}>
            {t("先去配模型")}
          </button>
        )}
        <button className={hasProvider ? ui.btnPrimary : ui.btnGhost} onClick={onCreateBranch}>
          {t("+ 新建 Branch")}
        </button>
      </div>
    </div>
  );
}

/** 多终端区：每 tab 一个独立终端实例（instanceId=tab:terminal:N），非激活项只隐藏保活（active=false），切 Thread 才整体卸载（key 在 App 侧）。 */
export function TerminalAreas({
  threadId,
  terminals,
  activeTerminal,
  onInsert,
  onSend,
}: {
  threadId: string;
  terminals: string[];
  activeTerminal: string | null;
  onInsert: (text: string) => void;
  onSend: (text: string) => void;
}) {
  return (
    <>
      {terminals.map((id) => {
        const visible = activeTerminal === id;
        return (
          <div key={`${threadId}:${id}`} className={visible ? shell.terminalArea : `${shell.terminalArea} ${shell.hidden}`}>
            <Suspense fallback={<LazyFallback />}>
              <TerminalView key={`tab:${id}`} threadId={threadId} active={visible} instanceId={`tab:${id}`} onInsertToThread={onInsert} onSendToThread={onSend} />
            </Suspense>
          </div>
        );
      })}
    </>
  );
}

/** 右侧终端面板挂载块：210ms 延迟卸载由 App 的 useRightPanelMount 管，这里只出 Suspense + 面板本体。 */
export function RightPanelMount({
  tid,
  width,
  panelOpen,
  onResize,
  onClose,
  onInsert,
  onSend,
}: {
  tid: string;
  width: number;
  panelOpen: boolean;
  onResize: (w: number) => void;
  onClose: () => void;
  onInsert: (text: string) => void;
  onSend: (text: string) => void;
}) {
  return (
    <Suspense fallback={<div className={shell.rightPanel}><LazyFallback /></div>}>
      <RightTerminalPanel
        key={tid}
        threadId={tid}
        width={width}
        panelOpen={panelOpen}
        onResize={onResize}
        onClose={onClose}
        onInsertToThread={onInsert}
        onSendToThread={onSend}
      />
    </Suspense>
  );
}

/** 设置弹窗：Dialog 外壳（含 WP14 的 closeGuardRef 请求关闭回调）+ 懒加载 Settings 本体。 */
export function SettingsDialog({
  online,
  providers,
  onProvidersChange,
  initialTab,
  currentSelection,
  switchDisabledReason,
  onSwitchModel,
  closeGuardRef,
  onClose,
  onRequestClose,
  branches,
  archivedThreads,
  allThreads,
  onUnarchive,
  onUnarchiveBranch,
}: {
  online: boolean;
  providers: ProviderInfo[];
  onProvidersChange: (ps: ProviderInfo[]) => void;
  initialTab?: SettingsTab;
  currentSelection?: { provider: string; model: string };
  switchDisabledReason?: string;
  onSwitchModel: (providerId: string, model: string) => Promise<boolean | string>;
  closeGuardRef?: RefObject<SettingsCloseGuard | null>;
  onClose: () => void;
  onRequestClose: () => void;
  /** 设置页归档管理的数据与取消归档回调，原样转给懒加载的 Settings 本体。 */
  branches: Branch[];
  archivedThreads: Thread[];
  allThreads?: Thread[];
  onUnarchive: (id: string) => void;
  onUnarchiveBranch: (id: string) => void;
}) {
  const t = useT();
  return (
    <Dialog open={true} label={t("设置")} maskClassName={ui.dialogMask} className={`${ui.dialog} flex h-[min(640px,calc(100dvh-40px))] max-h-none! max-w-[860px]! flex-col overflow-hidden! max-[720px]:h-[min(640px,calc(100dvh-24px))] max-[720px]:max-w-full!`} onRequestClose={onRequestClose}>
      <Suspense fallback={<LazyFallback />}>
        <SettingsLazy
          online={online}
          providers={providers}
          onProvidersChange={onProvidersChange}
          initialTab={initialTab}
          currentSelection={currentSelection}
          switchDisabledReason={switchDisabledReason}
          onSwitchModel={onSwitchModel}
          closeGuardRef={closeGuardRef}
          onClose={onClose}
          branches={branches}
          archivedThreads={archivedThreads}
          allThreads={allThreads}
          onUnarchive={onUnarchive}
          onUnarchiveBranch={onUnarchiveBranch}
        />
      </Suspense>
    </Dialog>
  );
}
