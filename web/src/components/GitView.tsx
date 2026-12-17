import { useCallback, useState } from "react";
import { getGitChanges, gitPull, gitPush, toErrorMessage } from "../api/client";
import { usePolling } from "../hooks/usePolling";
import { log } from "../log";
import type { GitChangesResult } from "../types";
import { showToast } from "../utils/toast";
import BranchesPage from "./git/BranchesPage";
import ChangesPage from "./git/ChangesPage";
import HistoryPage from "./git/HistoryPage";
import RemotesPage from "./git/RemotesPage";
import { GitBusyContext, Hint, OpError, PANE_DEFAULT_WIDTH, useGitBusyGate } from "./git/shared";
import StashesPage from "./git/StashesPage";
import WorktreesPage from "./git/WorktreesPage";
import { Icon } from "./icons";

// Git 视图容器（crossh 风格）：顶部子页签条 + 当前子页 + 底部状态栏。
// 状态栏数据统一来自 /git/changes（打开即拉 + 8s 轮询，页面隐藏不拉，手动刷新即时）；
// 子页各自按同一个 tick 轮询自身数据，故任一时刻只轮询当前页。

type GitPage = "changes" | "history" | "branches" | "stashes" | "remotes" | "worktrees";

const PAGES: readonly { id: GitPage; label: string }[] = [
  { id: "changes", label: "更改" },
  { id: "history", label: "历史" },
  { id: "branches", label: "分支" },
  { id: "stashes", label: "暂存" },
  { id: "remotes", label: "远端" },
  { id: "worktrees", label: "工作树" },
];

export default function GitView({ threadId }: { threadId: string }) {
  const [page, setPage] = useState<GitPage>("changes");
  const [tick, setTick] = useState(0);
  const [changes, setChanges] = useState<GitChangesResult | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [wrap, setWrap] = useState(false);
  const [paneWidth, setPaneWidth] = useState(PANE_DEFAULT_WIDTH);
  // 状态栏推拉与各子页写操作共用这一把 busy（Provider 往下给 useGitOp）。
  const gitBusy = useGitBusyGate();
  const busy = gitBusy.busy;
  const refresh = useCallback(() => setTick((t) => t + 1), []);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    if (document.hidden) return;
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

  const doGitAction = async (kind: "pull" | "push") => {
    if (!gitBusy.tryStart()) return;
    try {
      const r = kind === "pull" ? await gitPull(threadId) : await gitPush(threadId);
      const fallback = kind === "pull" ? "拉取成功" : "推送成功";
      showToast(r.message !== "" ? r.message : fallback, "success");
      manualRefresh();
    } catch (e) {
      log.warn("git_view.git_action_failed", "Git 推拉失败 kind=" + kind + " thread=" + threadId, e);
      showToast(toErrorMessage(e), "error");
    } finally {
      gitBusy.end();
    }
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
    if (!changes) return <Hint text={error !== "" ? error : "加载中…"} />;
    if (!changes.isGit) return <Hint text="当前工作区不是 git 仓库" />;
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
    <GitBusyContext.Provider value={gitBusy}>
      <div className="gv">
        <nav className="gv-tabs" aria-label="Git 页面">
          {PAGES.map((p) => (
            <button
              key={p.id}
              type="button"
              className={p.id === page ? "gv-tab is-active" : "gv-tab"}
              aria-current={p.id === page ? true : undefined}
              onClick={() => setPage(p.id)}
            >
              {p.label}
            </button>
          ))}
        </nav>
        {/* 状态栏数据（/git/changes）加载失败时只有「更改」页有 banner，其它页补一条同款错误条。 */}
        <OpError text={page === "changes" ? "" : error} />
        <div className="gv-body">{body()}</div>
        <div className="gv-status">
          {changes?.isGit ? (
            <>
              <button
                type="button"
                className="gv-status-branch"
                title="打开分支页"
                onClick={() => setPage("branches")}
              >
                {changes.branch || "detached"}
              </button>
              {hash !== "" ? <span className="gv-status-hash">{hash.slice(0, 7)}</span> : null}
                {ahead > 0 ? <span className="gv-status-count">↑{ahead}</span> : null}
                {behind > 0 ? <span className="gv-status-count">↓{behind}</span> : null}
                {clean ? (
                  <span className="gv-status-clean">干净</span>
                ) : (
                  <>
                    {staged > 0 ? <span className="gv-status-count gv-count-staged">+{staged}</span> : null}
                    {modified > 0 ? <span className="gv-status-count gv-count-modified">~{modified}</span> : null}
                    {untracked > 0 ? <span className="gv-status-count gv-count-untracked">?{untracked}</span> : null}
                    {conflicts > 0 ? <span className="gv-status-count gv-count-conflict">!{conflicts}</span> : null}
                  </>
                )}
              {ins + del > 0 ? (
                <span className="gv-stat">
                  <span className="git-add">+{ins}</span>
                  <span className="git-del">−{del}</span>
                </span>
              ) : null}
            </>
          ) : null}
          <span className="gv-toolbar-spacer" />
          <div className="gv-status-actions">
            <button
              type="button"
              className="gv-icon-btn"
              title="拉取"
              aria-label="拉取"
              disabled={busy}
              onClick={() => void doGitAction("pull")}
            >
              <Icon name="git-pull" size={14} strokeWidth={2} />
            </button>
            <button
              type="button"
              className="gv-icon-btn"
              title="推送"
              aria-label="推送"
              disabled={busy}
              onClick={() => void doGitAction("push")}
            >
              <Icon name="git-push" size={14} strokeWidth={2} />
            </button>
            <button
              type="button"
              className="gv-icon-btn"
              title="刷新"
              aria-label="刷新"
              disabled={loading || busy}
              onClick={manualRefresh}
            >
              <Icon name="refresh" size={14} strokeWidth={2} />
            </button>
            <button
              type="button"
              className={wrap ? "gv-icon-btn is-active" : "gv-icon-btn"}
              title="折行"
              aria-label="折行"
              aria-pressed={wrap}
              onClick={() => setWrap((v) => !v)}
            >
              <Icon name="text-wrap" size={14} strokeWidth={2} />
            </button>
          </div>
        </div>
      </div>
    </GitBusyContext.Provider>
  );
}
