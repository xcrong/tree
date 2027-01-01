import { useCallback, useState, type MouseEvent as ReactMouseEvent } from "react";
import type { GitStatusInfo } from "../types";
import { useT } from "../i18n";
import { Icon } from "./icons";
import { ui } from "./primitives";
import { gitUi as styles } from "./git/gitUi";

// 推拉可用性谓词（底栏与 Git 视图唯一口径）：有 upstream 且领先才露推送、落后才露拉取；
// 飞行中仍渲染该钮（点击瞬间按钮不能消失，禁用/“推送中…”原地挂着，靠 inflight 保住正在跑的那个）。
function gitActionAvailability(
  git: GitStatusInfo | null | undefined,
  inflight: "push" | "pull" | null,
): { push: boolean; pull: boolean } {
  const upstream = git?.upstream ?? "";
  const ahead = git?.ahead ?? 0;
  const behind = git?.behind ?? 0;
  return {
    push: upstream !== "" && (ahead > 0 || inflight === "push"),
    pull: upstream !== "" && (behind > 0 || inflight === "pull"),
  };
}

// 推拉按钮 + 两步确认（底栏 GitStatus 与 GitView 状态栏共用同一套：可用性、确认、禁用）；
// 结果反馈统一走全局 toast（useGitContextPolling.handleGitAction 里发）。
// 单击只展开行内确认（再点同钮收起），确认钮才真正执行；确认快照带 {kind, branch, upstream, workdir}，
// 身份三元组任一变化（切 Thread/新分支/换 upstream/换 workdir，含轮询替换快照）即失效，
// 不替漂移对象动手；ahead/behind 不入快照（同分支正常增减不失效）。
export function GitPushPullActions({
  git,
  busy,
  inflight,
  workdir,
  buttonClassName,
  confirmShrink,
  onAction,
}: {
  git: GitStatusInfo | null | undefined;
  /** 共享闸门飞行态（含 Git 视图其它写操作）：飞行中两按钮禁用、不露确认行。 */
  busy: boolean;
  /** 正在执行的推拉类型（仅 push/pull 飞行时有值）：标题显“推送中…”并保住该钮可见。 */
  inflight: "push" | "pull" | null;
  /** 进确认快照作身份三元组之一（切工作区即失效）。 */
  workdir?: string;
  /** 图标钮类名（底栏 gitAction / Git 视图 gvIconBtn 各用既有样式）。 */
  buttonClassName: string;
  /** Git 视图状态栏内确认行可收缩省略（原 .gv-status .git-confirm 后代规则）；底栏不传。 */
  confirmShrink?: boolean;
  onAction: (kind: "push" | "pull") => void;
}) {
  const t = useT();
  const branch = git?.branch ?? "";
  const upstream = git?.upstream ?? "";
  const currentWorkdir = workdir ?? "";
  const [pendingConfirm, setPendingConfirm] = useState<{
    kind: "push" | "pull";
    branch: string;
    upstream: string;
    workdir: string;
  } | null>(null);
  // 渲染期派生遮蔽：快照与当前三元组不全等本帧即视为无确认（不露旧对象配新文案的一拍闪烁）；
  // 全部渲染面（标题/aria-expanded/确认行/钮文案）只认 activePending，raw pendingConfirm 不进 JSX。
  const activePending =
    pendingConfirm != null &&
    pendingConfirm.branch === branch &&
    pendingConfirm.upstream === upstream &&
    pendingConfirm.workdir === currentWorkdir
      ? pendingConfirm
      : null;
  // 渲染期调整（React「props 变化时调整 state」式）：三元组变化后丢弃陈旧确认快照，
  // 不再靠 effect 二次渲染清理，也不给切回原三元组复活旧确认的机会。
  if (pendingConfirm != null && activePending == null) setPendingConfirm(null);
  const handlePushClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      setPendingConfirm(
        activePending?.kind === "push"
          ? null
          : { kind: "push", branch, upstream, workdir: currentWorkdir },
      );
    },
    [activePending, branch, upstream, currentWorkdir],
  );
  const handlePullClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      setPendingConfirm(
        activePending?.kind === "pull"
          ? null
          : { kind: "pull", branch, upstream, workdir: currentWorkdir },
      );
    },
    [activePending, branch, upstream, currentWorkdir],
  );
  const handleConfirmClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      // 执行前再校验快照全等：派生遮蔽的是渲染面，这里兜点击竞态；不等只清不执行，绝不替漂移对象动手。
      if (
        !pendingConfirm ||
        pendingConfirm.branch !== branch ||
        pendingConfirm.upstream !== upstream ||
        pendingConfirm.workdir !== currentWorkdir
      ) {
        setPendingConfirm(null);
        return;
      }
      const kind = pendingConfirm.kind;
      setPendingConfirm(null);
      onAction(kind);
    },
    [pendingConfirm, branch, upstream, currentWorkdir, onAction],
  );
  const handleCancelConfirmClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      setPendingConfirm(null);
    },
    [],
  );
  if (!git || !git.isGit) return null;
  const avail = gitActionAvailability(git, inflight);
  if (!avail.push && !avail.pull) return null;
  const ahead = git.ahead ?? 0;
  const behind = git.behind ?? 0;
  const pushTitle =
    inflight === "push"
      ? t("推送中…")
      : activePending?.kind === "push"
        ? t("确认推送 {branch} 到 {upstream}（领先 {ahead}）", { branch, upstream, ahead })
        : t("推送 {branch} 到 {upstream}（需确认）", { branch, upstream });
  const pullTitle =
    inflight === "pull"
      ? t("拉取中…")
      : activePending?.kind === "pull"
        ? t("确认拉取 {branch} → {upstream}（落后 {behind}）", { branch, upstream, behind })
        : t("拉取 {upstream} 并快进合并（不产生 merge commit，需确认）", { upstream });
  // 确认行文案：分支与 upstream 同显，计数取现有 git.ahead/git.behind 真值字段；busy 时不露确认行（飞行态与反馈不变）。
  const confirmVisible =
    !busy && ((activePending?.kind === "push" && avail.push) || (activePending?.kind === "pull" && avail.pull));
  const confirmText = activePending
    ? activePending.kind === "push"
      ? t("推送 {branch} → {upstream}（领先 {ahead}）", { branch, upstream, ahead })
      : t("拉取 {branch} → {upstream}（落后 {behind}，快进合并）", { branch, upstream, behind })
    : "";
  return (
    <>
      <span className={styles.gitActions}>
        {avail.push ? (
          <button
            type="button"
            className={buttonClassName}
            onClick={handlePushClick}
            disabled={busy}
            aria-expanded={activePending?.kind === "push"}
            title={pushTitle}
            aria-label={pushTitle}
          >
            <Icon name="git-push" size={12} strokeWidth={2} />
          </button>
        ) : null}
        {avail.pull ? (
          <button
            type="button"
            className={buttonClassName}
            onClick={handlePullClick}
            disabled={busy}
            aria-expanded={activePending?.kind === "pull"}
            title={pullTitle}
            aria-label={pullTitle}
          >
            <Icon name="git-pull" size={12} strokeWidth={2} />
          </button>
        ) : null}
      </span>
      {confirmVisible ? (
        <span className={confirmShrink ? styles.gitConfirmShrink : styles.gitConfirm} role="group" aria-label={confirmText}>
          <span className={confirmShrink ? styles.gitConfirmTextShrink : styles.gitConfirmText}>{confirmText}</span>
          <button
            type="button"
            className={styles.gitConfirmBtn}
            onClick={handleConfirmClick}
            title={confirmText}
            aria-label={confirmText}
          >
            {activePending?.kind === "push" ? t("确认推送") : t("确认拉取")}
          </button>
          <button
            type="button"
            className={`${ui.btnGhost} ${styles.gitConfirmCancel}`}
            onClick={handleCancelConfirmClick}
            title={t("取消")}
            aria-label={t("取消")}
          >
            {t("取消")}
          </button>
        </span>
      ) : null}
    </>
  );
}
