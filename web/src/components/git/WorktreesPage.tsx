import { useState } from "react";
import { getGitWorktrees, gitWorktree, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { log } from "../../log";
import type { GitWorktree } from "../../types";
import { copyText } from "../../utils/clipboard";
import { ConfirmBar, Hint, OpError, RefreshButton, useGitOp } from "./shared";
import styles from "./git.module.css";

// 「工作树」页：新建/清理/删除 + 加解锁。删除遇未提交改动时后端原文触发二次确认，确认后带 force 重发。
// 下面这串必须与后端 internal/transport/http_git_view_ops.go 里 removeWorktree 返回的错误原文
// 精确一致（逐字符比对，改一边就得改另一边），否则确认条永远不弹、错误只当普通失败展示。
const DIRTY_REMOVE_ERROR = "工作树有未提交改动，需二次确认后强制删除";

export default function WorktreesPage({
  threadId,
  tick,
  onRefresh,
}: {
  threadId: string;
  tick: number;
  onRefresh: () => void;
}) {
  const t = useT();
  const [worktrees, setWorktrees] = useState<GitWorktree[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [formOpen, setFormOpen] = useState(false);
  const [path, setPath] = useState("");
  const [branch, setBranch] = useState("");
  const [pendingRemove, setPendingRemove] = useState("");
  const [pendingForce, setPendingForce] = useState("");
  const [copied, setCopied] = useState("");
  const { busy, opError, run } = useGitOp(threadId, onRefresh);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitWorktrees(threadId)
      .then((list) => {
        if (!current()) return;
        setWorktrees(list);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.worktrees_failed", "工作树列表加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  const submit = () => {
    const p = path.trim();
    if (p === "") return;
    void run(async () => {
      await gitWorktree(threadId, "add", { path: p, ...(branch.trim() !== "" ? { branch: branch.trim() } : {}) });
      setPath("");
      setBranch("");
      setFormOpen(false);
    }, "git_view.worktree_add_failed");
  };

  const removeWorktree = (target: string, force: boolean) => {
    void run(
      () => gitWorktree(threadId, "remove", { path: target, ...(force ? { force: true } : {}) }),
      "git_view.worktree_remove_failed",
      (message) => {
        // 后端要求二次确认的错误原文 → 弹确认，确认后带 force 重发。
        if (message !== DIRTY_REMOVE_ERROR || force) return false;
        setPendingForce(target);
        return true;
      },
    );
  };

  // 浏览器不能替用户开本地目录：按钮实为复制路径，给 1.5s「已复制」反馈（与分支/远端页同口径）。
  const copyPath = (target: string) => {
    void copyText(target).then((ok) => {
      if (!ok) return;
      setCopied(target);
      window.setTimeout(() => setCopied((cur) => (cur === target ? "" : cur)), 1500);
    });
  };

  const renderList = () => {
    if (error !== "" && worktrees === null) return <Hint text={error} />;
    if (worktrees === null) return <Hint text={t("加载中…")} />;
    if (worktrees.length === 0) return <Hint text={t("暂无工作树")} />;
    return (
      <div className={styles.gvList}>
        {worktrees.map((w) => {
          const head = w.head.slice(0, 7);
          const subtitle = w.branch ?? (w.detached ? t("detached {head}", { head }) : head);
          return (
            <div className={`${styles.gvRow} ${styles.gvCardRow}`} key={w.path}>
              <div className={styles.gvCardTop}>
                <span className={`${styles.gvCardTitle} ${styles.gvCardEllipsis}`} title={w.path}>
                  {w.path}
                </span>
                {w.isMain ? <span className={`${styles.gvBadge} ${styles.gvBadgeOk}`}>{t("主")}</span> : null}
                {w.locked ? (
                  <span className={`${styles.gvBadge} ${styles.gvBadgeInfo}`} title={w.lockReason}>
                    {t("已锁定")}
                  </span>
                ) : null}
                {w.prunable ? (
                  <span className={`${styles.gvBadge} ${styles.gvBadgeWarn}`} title={w.prunableReason}>
                    {t("可清理")}
                  </span>
                ) : null}
                {w.bare ? <span className={`${styles.gvBadge} ${styles.gvBadgeInfo}`}>{t("裸")}</span> : null}
              </div>
              <div className={styles.gvCardDetail}>
                <span className={styles.gvCardSub}>{head}</span>
                <span className={`${styles.gvCardSub} ${styles.gvCardEllipsis}`} title={subtitle}>
                  {subtitle}
                </span>
                <span className={styles.gvToolbarSpacer} />
                <button
                  type="button"
                  className={styles.gvBtn}
                  title={t("复制工作树路径")}
                  onClick={() => copyPath(w.path)}
                >
                  {copied === w.path ? t("已复制") : t("复制路径")}
                </button>
                {w.locked ? (
                  <button
                    type="button"
                    className={styles.gvBtn}
                    disabled={busy}
                    onClick={() => void run(() => gitWorktree(threadId, "unlock", { path: w.path }), "git_view.worktree_unlock_failed")}
                  >
                    {t("解锁")}
                  </button>
                ) : w.isMain ? null : (
                  <button
                    type="button"
                    className={styles.gvBtn}
                    disabled={busy}
                    onClick={() => void run(() => gitWorktree(threadId, "lock", { path: w.path }), "git_view.worktree_lock_failed")}
                  >
                    {t("加锁")}
                  </button>
                )}
                {w.isMain ? null : (
                  <button
                    type="button"
                    className={`${styles.gvBtn} ${styles.isDanger}`}
                    disabled={busy}
                    onClick={() => setPendingRemove(w.path)}
                  >
                    {t("删除")}
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </div>
    );
  };

  return (
    <div className={`${styles.gvPane} ${styles.gvPaneFull}`}>
      <div className={styles.gvToolbar}>
        <span className={styles.gvToolbarTitle}>{t("工作树")}</span>
        <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => setFormOpen(true)}>
          {t("新建工作树")}
        </button>
        <button
          type="button"
          className={styles.gvBtn}
          disabled={busy}
          onClick={() => void run(() => gitWorktree(threadId, "prune"), "git_view.worktree_prune_failed")}
        >
          {t("清理")}
        </button>
        <span className={styles.gvToolbarSpacer} />
        <RefreshButton
          loading={loading}
          onRefresh={() => {
            setLoading(true);
            onRefresh();
          }}
        />
      </div>
      {formOpen ? (
        <div className={styles.gvForm}>
          <label className={styles.gvFormRow}>
            <span className={styles.gvFormLabel}>{t("路径")}</span>
            <input
              className={styles.gvInput}
              placeholder="/path/to/linked"
              value={path}
              onChange={(e) => setPath(e.target.value)}
            />
          </label>
          <label className={styles.gvFormRow}>
            <span className={styles.gvFormLabel}>{t("分支名")}</span>
            <input
              className={styles.gvInput}
              placeholder={t("留空用当前 HEAD，已存在则检出，不存在则新建")}
              value={branch}
              onChange={(e) => setBranch(e.target.value)}
            />
          </label>
          <div className={styles.gvFormActions}>
            <button
              type="button"
              className={styles.gvBtn}
              onClick={() => {
                setFormOpen(false);
                setPath("");
                setBranch("");
              }}
            >
              {t("取消")}
            </button>
            <button type="button" className={styles.gvBtn} disabled={busy || path.trim() === ""} onClick={submit}>
              {t("添加")}
            </button>
          </div>
        </div>
      ) : null}
      {pendingRemove !== "" ? (
        <ConfirmBar title={t("确定删除这个工作树？")} detail={pendingRemove}>
          <button type="button" className={styles.gvBtn} onClick={() => setPendingRemove("")}>
            {t("取消")}
          </button>
          <button
            type="button"
            className={`${styles.gvBtn} ${styles.isDangerSolid}`}
            disabled={busy}
            onClick={() => {
              const target = pendingRemove;
              setPendingRemove("");
              removeWorktree(target, false);
            }}
          >
            {t("删除")}
          </button>
        </ConfirmBar>
      ) : null}
      {pendingForce !== "" ? (
        <ConfirmBar title={t("有未提交改动，确定强制删除？")} detail={pendingForce}>
          <button type="button" className={styles.gvBtn} onClick={() => setPendingForce("")}>
            {t("取消")}
          </button>
          <button
            type="button"
            className={`${styles.gvBtn} ${styles.isDangerSolid}`}
            disabled={busy}
            onClick={() => {
              const target = pendingForce;
              setPendingForce("");
              removeWorktree(target, true);
            }}
          >
            {t("强制删除")}
          </button>
        </ConfirmBar>
      ) : null}
      <OpError text={opError !== "" ? opError : worktrees !== null ? error : ""} />
      {renderList()}
    </div>
  );
}
