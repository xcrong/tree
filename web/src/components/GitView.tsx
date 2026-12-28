import { useCallback, useState } from "react";
import { getGitChanges, toErrorMessage } from "../api/client";
import { useT } from "../i18n";
import { usePolling } from "../hooks/usePolling";
import { log } from "../log";
import type { GitChangesResult, GitStatusInfo } from "../types";
import BranchesPage from "./git/BranchesPage";
import ChangesPage from "./git/ChangesPage";
import HistoryPage from "./git/HistoryPage";
import RemotesPage from "./git/RemotesPage";
import { Hint, OpError, PANE_DEFAULT_WIDTH } from "./git/shared";
import StashesPage from "./git/StashesPage";
import WorktreesPage from "./git/WorktreesPage";
import { GitPushPullActions } from "./GitPushPull";
import { Icon } from "./icons";
import styles from "./git/git.module.css";

// Git 视图容器（crossh 风格）：顶部子页签条 + 当前子页 + 底部状态栏。
// 状态栏数据统一来自 /git/changes（打开即拉 + 8s 轮询，页面隐藏不拉，手动刷新即时）；
// 子页各自按同一个 tick 轮询自身数据，故任一时刻只轮询当前页。

type GitPage = "changes" | "history" | "branches" | "stashes" | "remotes" | "worktrees";

export default function GitView({
  threadId,
  git,
  workdir,
  gitBusy,
  gitAction,
  onGitAction,
}: {
  threadId: string;
  /** 底栏同源 git 一眼状态（含 upstream）：推拉可用性谓词两边同口径。 */
  git: GitStatusInfo | null;
  /** 当前 Thread 工作区路径（进确认快照做身份三元组之一）。 */
  workdir: string;
  /** 共享写操作闸门飞行态（底栏推拉与各子页写操作共用 App 层同一把闸门）。 */
  gitBusy: boolean;
  /** 正在执行的推拉类型（按钮标题“推送中…”并保住该钮可见）。 */
  gitAction: "push" | "pull" | null;
  /** 走 App 侧同一推拉执行入口（闸门/确认/反馈同底栏），成功返回 true。 */
  onGitAction: (kind: "push" | "pull") => Promise<boolean>;
}) {
  const t = useT();
  const [page, setPage] = useState<GitPage>("changes");
  const [tick, setTick] = useState(0);
  const [changes, setChanges] = useState<GitChangesResult | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [wrap, setWrap] = useState(false);
  const [paneWidth, setPaneWidth] = useState(PANE_DEFAULT_WIDTH);
  const refresh = useCallback(() => setTick((n) => n + 1), []);

  const pages: readonly { id: GitPage; label: string }[] = [
    { id: "changes", label: t("更改") },
    { id: "history", label: t("历史") },
    { id: "branches", label: t("分支") },
    { id: "stashes", label: t("暂存") },
    { id: "remotes", label: t("远端") },
    { id: "worktrees", label: t("工作树") },
  ];

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitChanges(threadId)
      .then((c) => {
        if (!current()) return;
        setChanges(c);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.changes_failed", "Git 状态加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  const manualRefresh = () => {
    setLoading(true);
    refresh();
  };

  // 推拉走 App 侧同一入口（共享闸门 + 同一套确认/反馈）；成功后刷本视图状态栏与当前子页。
  const doGitAction = async (kind: "push" | "pull") => {
    if (await onGitAction(kind)) manualRefresh();
  };

  const all = changes?.changes ?? [];
  let staged = 0;
  let modified = 0;
  let untracked = 0;
  let conflicts = 0;
  for (const c of all) {
    if (c.status === "!") {
      conflicts += 1;
      continue;
    }
    if (c.staged) {
      staged += 1;
      continue;
    }
    if (c.status === "?") untracked += 1;
    else modified += 1;
  }
  const clean = all.length === 0;
  const ins = changes?.insertions ?? 0;
  const del = changes?.deletions ?? 0;
  const ahead = changes?.ahead ?? 0;
  const behind = changes?.behind ?? 0;
  const hash = changes?.hash ?? "";

  const body = () => {
    if (!changes) {
      if (error !== "") {
        return (
          <div className={styles.gvHint} role="alert">
            <span>{error}</span>
            <button type="button" className={styles.gvBtn} onClick={manualRefresh} disabled={loading}>
              {t("重试")}
            </button>
          </div>
        );
      }
      return <div className={styles.gvHint} role="status">{t("加载中…")}</div>;
    }
    if (!changes.isGit) return <Hint text={t("当前工作区不是 git 仓库")} />;
    switch (page) {
      case "changes":
        return (
          <ChangesPage
            threadId={threadId}
            changes={changes}
            error={error}
            tick={tick}
            wrap={wrap}
            onToggleWrap={() => setWrap((v) => !v)}
            paneWidth={paneWidth}
            onPaneWidth={setPaneWidth}
            onChanged={refresh}
          />
        );
      case "history":
        return (
          <HistoryPage
            threadId={threadId}
            tick={tick}
            wrap={wrap}
            paneWidth={paneWidth}
            onPaneWidth={setPaneWidth}
            onRefresh={refresh}
          />
        );
      case "branches":
        return <BranchesPage threadId={threadId} tick={tick} onRefresh={refresh} />;
      case "stashes":
        return <StashesPage threadId={threadId} tick={tick} onRefresh={refresh} />;
      case "remotes":
        return <RemotesPage threadId={threadId} tick={tick} onRefresh={refresh} />;
      case "worktrees":
        return <WorktreesPage threadId={threadId} tick={tick} onRefresh={refresh} />;
    }
  };

  return (
    <div className={styles.gv}>
        <nav className={styles.gvTabs} aria-label={t("Git 页面")}>
          {pages.map((p) => (
            <button
              key={p.id}
              type="button"
              className={p.id === page ? `${styles.gvTab} ${styles.isActive}` : styles.gvTab}
              aria-current={p.id === page ? true : undefined}
              onClick={() => setPage(p.id)}
            >
              {p.label}
            </button>
          ))}
        </nav>
        {/* 状态栏数据（/git/changes）加载失败时只有「更改」页有 banner，其它页补一条同款错误条。 */}
        <OpError text={page === "changes" ? "" : error} />
        <div className={styles.gvBody}>{body()}</div>
        <div className={styles.gvStatus}>
          {changes?.isGit ? (
            <>
              <button
                type="button"
                className={styles.gvStatusBranch}
                title={t("打开分支页")}
                onClick={() => setPage("branches")}
              >
                {changes.branch || "detached"}
              </button>
              {hash !== "" ? <span className={styles.gvStatusHash}>{hash.slice(0, 7)}</span> : null}
                {ahead > 0 ? <span className={styles.gvStatusCount}>↑{ahead}</span> : null}
                {behind > 0 ? <span className={styles.gvStatusCount}>↓{behind}</span> : null}
                {clean ? (
                  <span className={styles.gvStatusClean}>{t("干净")}</span>
                ) : (
                  <>
                    {staged > 0 ? <span className={`${styles.gvStatusCount} ${styles.gvCountStaged}`}>+{staged}</span> : null}
                    {modified > 0 ? <span className={`${styles.gvStatusCount} ${styles.gvCountModified}`}>~{modified}</span> : null}
                    {untracked > 0 ? <span className={`${styles.gvStatusCount} ${styles.gvCountUntracked}`}>?{untracked}</span> : null}
                    {conflicts > 0 ? <span className={`${styles.gvStatusCount} ${styles.gvCountConflict}`}>!{conflicts}</span> : null}
                  </>
                )}
              {ins + del > 0 ? (
                <span className={styles.gvStat}>
                  <span className={styles.gitAdd}>+{ins}</span>
                  <span className={styles.gitDel}>−{del}</span>
                </span>
              ) : null}
            </>
          ) : null}
          <span className={styles.gvToolbarSpacer} />
          <div className={styles.gvStatusActions}>
            <GitPushPullActions
              git={git}
              busy={gitBusy}
              inflight={gitAction}
              workdir={workdir}
              buttonClassName={styles.gvIconBtn}
              onAction={(kind) => void doGitAction(kind)}
            />
            <button
              type="button"
              className={styles.gvIconBtn}
              title={t("刷新")}
              aria-label={t("刷新")}
              disabled={loading || gitBusy}
              onClick={manualRefresh}
            >
              <Icon name="refresh" size={14} strokeWidth={2} />
            </button>
            <button
              type="button"
              className={wrap ? `${styles.gvIconBtn} ${styles.isActive}` : styles.gvIconBtn}
              title={t("折行")}
              aria-label={t("折行")}
              aria-pressed={wrap}
              onClick={() => setWrap((v) => !v)}
            >
              <Icon name="text-wrap" size={14} strokeWidth={2} />
            </button>
          </div>
        </div>
    </div>
  );
}
