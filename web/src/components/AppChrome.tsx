// App 主区的展示块外移（手动 Branch 表单、移动模型下拉、空态视图、终端区、右屏、设置弹窗）：
// 只做展示与转发，状态与回调仍归 App 单点管理；从 App.tsx 拆出以守单文件 1000 行红线。
import { Suspense, lazy, useCallback, useMemo, useState, type ChangeEvent, type ReactNode, type RefObject } from "react";
import Dialog from "./Dialog";
import PixelTree from "./PixelTree";
import type { SettingsCloseGuard, SettingsTab } from "./Settings";
import type { Branch, ProviderInfo, StatusInfo, Thread } from "../types";
import { createBranch, toErrorMessage } from "../api/client";
import { t, useT } from "../i18n";
import { log } from "../log";
import { buildCombos, comboValue, parseCombo } from "../utils/providerCombos";
import { showToast } from "../utils/toast";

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
    <div className="brand-empty" role="status">
      <span className="brand-empty-tree"><PixelTree kind="sapling" scale={1.6} growth /></span>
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

/** 手动路径回落建 Branch 的状态与提交（原生目录框失败时启用）：path 给绝对路径走绑定目录，
 *  null 走临时 Branch（后端 POST /api/branches 支持空 path）。失败把后端原文留在框下展示。 */
export function useManualBranch(adopt: (nb: Branch) => void, onConnected: () => void) {
  const [open, setOpen] = useState(false);
  const [path, setPath] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState<"path" | "temp" | null>(null);
  const submit = useCallback(
    async (p: string | null, kind: "path" | "temp"): Promise<Branch | null> => {
      if (submitting) return null;
      setSubmitting(kind);
      setError("");
      try {
        const nb = p === null ? await createBranch({}) : await createBranch({ path: p });
        adopt(nb);
        setOpen(false);
        setPath("");
        onConnected();
        return nb;
      } catch (e) {
        log.warn("app.create_branch_manual_failed", "手动路径新建 Branch 失败", e);
        const msg = toErrorMessage(e);
        setError(msg);
        showToast(t("新建 Branch 失败：{msg}", { msg }), "error");
        return null;
      } finally {
        setSubmitting(null);
      }
    },
    [adopt, onConnected, submitting],
  );
  const submitPath = useCallback(() => {
    void submit(path.trim(), "path");
  }, [submit, path]);
  const submitTemp = useCallback(() => {
    void submit(null, "temp");
  }, [submit]);
  const cancel = useCallback(() => {
    setOpen(false);
    setError("");
  }, []);
  return { open, setOpen, path, setPath, error, setError, submitting, submitPath, submitTemp, cancel };
}

/** 手动路径回落表单：空态在「+ 新建 Branch」钮原位展开；已有 Branch 时在主区上方展开（同一表单两处落点）。 */
export function ManualBranchForm({
  path,
  submitting,
  error,
  onPathChange,
  onSubmitPath,
  onSubmitTemp,
  onCancel,
}: {
  path: string;
  submitting: "path" | "temp" | null;
  error: string;
  onPathChange: (v: string) => void;
  onSubmitPath: () => void;
  onSubmitTemp: () => void;
  onCancel: () => void;
}) {
  const t = useT();
  return (
    <form
      className="manual-branch-fallback"
      onSubmit={(e) => {
        e.preventDefault();
        onSubmitPath();
      }}
    >
      <label className="manual-branch-label">
        {t("Branch 目录（绝对路径）")}
        <input
          type="text"
          className="manual-branch-input"
          value={path}
          onChange={(e) => onPathChange(e.target.value)}
          placeholder="/absolute/path/to/repo"
          disabled={submitting !== null}
        />
      </label>
      <div className="set-row">
        <button type="submit" className="btn-primary" disabled={submitting !== null || path.trim() === ""}>
          {submitting === "path" ? t("建 Branch 中…") : t("确认建 Branch")}
        </button>
        <button type="button" onClick={onSubmitTemp} disabled={submitting !== null}>
          {submitting === "temp" ? t("建 Branch 中…") : t("建临时 Branch（无目录）")}
        </button>
        <button type="button" onClick={onCancel} disabled={submitting !== null}>
          {t("取消")}
        </button>
      </div>
      {error && (
        <div className="manual-branch-error" role="alert">
          {error}
        </div>
      )}
    </form>
  );
}

/** 移动端顶栏紧凑模型下拉：≤768px 底栏 .status-right 整段隐藏，故顶栏补此入口（容器 .mobile-topbar 桌面 display:none）。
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
      className="mobile-model-select"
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
  branchPicking,
  onCreateBranch,
  onRetry,
  manualForm,
}: {
  kind: "loading" | "failed" | "empty";
  branchPicking: boolean;
  onCreateBranch: () => void;
  onRetry?: () => void;
  manualForm: ReactNode;
}) {
  const t = useT();
  if (kind === "loading") return <LazyFallback />;
  if (kind === "failed") {
    return (
      <div className="brand-empty" role="alert">
        <span className="brand-empty-tree"><PixelTree kind="oak" state="bare" scale={1.4} /></span>
        <span>{t("后端不可达，检查服务是否启动")}</span>
        {onRetry && (
          <div className="set-row" style={{ marginTop: 8 }}>
            <button type="button" className="btn-primary" onClick={onRetry}>
              {t("重试连接")}
            </button>
          </div>
        )}
      </div>
    );
  }
  return (
    <div className="brand-empty">
      <span className="brand-empty-tree"><PixelTree kind="sprout" scale={1.8} /></span>
      <span>{t("暂无 Branch，先新建 Branch 再建 Thread")}</span>
      <div className="set-row" style={{ marginTop: 8 }}>
        <button className="btn-primary" onClick={onCreateBranch} disabled={branchPicking}>
          {branchPicking ? t("等待系统选择…") : t("+ 新建 Branch")}
        </button>
      </div>
      {manualForm}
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
          <div key={`${threadId}:${id}`} className={visible ? "terminal-area" : "terminal-area hidden"}>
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
    <Suspense fallback={<div className="right-panel"><LazyFallback /></div>}>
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
}) {
  const t = useT();
  return (
    <Dialog open={true} label={t("设置")} maskClassName="dialog-mask" className="dialog settings-dialog" onRequestClose={onRequestClose}>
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
        />
      </Suspense>
    </Dialog>
  );
}
