import { useState } from "react";
import { getGitBranches, gitSwitchBranch, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { log } from "../../log";
import type { GitBranch } from "../../types";
import { copyText } from "../../utils/clipboard";
import { Hint, OpError, RefreshButton, useGitOp } from "./shared";
import styles from "./git.module.css";

// 「分支」页：本地分支列表。切换失败原文进 banner，复制分支名静默（失败不打扰）。
export default function BranchesPage({
  threadId,
  tick,
  onRefresh,
}: {
  threadId: string;
  tick: number;
  onRefresh: () => void;
}) {
  const t = useT();
  const [branches, setBranches] = useState<GitBranch[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState("");
  const { busy, opError, run } = useGitOp(threadId, onRefresh);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitBranches(threadId)
      .then((list) => {
        if (!current()) return;
        setBranches(list);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.branches_failed", "分支列表加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  const copyName = (name: string) => {
    void copyText(name).then((ok) => {
      if (!ok) return;
      setCopied(name);
      window.setTimeout(() => setCopied((cur) => (cur === name ? "" : cur)), 1500);
    });
  };

  const renderList = () => {
    if (error !== "" && branches === null) return <Hint text={error} />;
    if (branches === null) return <Hint text={t("加载中…")} />;
    if (branches.length === 0) return <Hint text={t("暂无本地分支")} />;
    return (
      <div className={styles.gvList}>
        {branches.map((b) => {
          const tracking = b.upstream
            ? b.upstreamGone
              ? t("{upstream} · 上游已删除", { upstream: b.upstream })
              : b.upstream
            : t("未配置上游");
          return (
            <div className={`${styles.gvRow} ${styles.gvCardRow}`} key={b.name}>
              <div className={styles.gvCardTop}>
                <span className={styles.gvCardTitle}>{b.name}</span>
                {b.current ? <span className={`${styles.gvBadge} ${styles.gvBadgeOk}`}>{t("当前")}</span> : null}
                {b.ahead > 0 ? <span className={`${styles.gvBadge} ${styles.gvBadgeInfo}`}>↑{b.ahead}</span> : null}
                {b.behind > 0 ? <span className={`${styles.gvBadge} ${styles.gvBadgeInfo}`}>↓{b.behind}</span> : null}
              </div>
              <div className={styles.gvCardDetail}>
                <span className={styles.gvCardSub}>{tracking}</span>
                <span className={`${styles.gvCardSub} ${styles.gvCardEllipsis}`} title={b.subject}>
                  {b.subject}
                </span>
                <span className={styles.gvToolbarSpacer} />
                <button
                  type="button"
                  className={styles.gvBtn}
                  disabled={b.current || busy}
                  onClick={() => void run(() => gitSwitchBranch(threadId, b.name), "git_view.switch_failed")}
                >
                  {t("切换")}
                </button>
                <button type="button" className={styles.gvBtn} onClick={() => copyName(b.name)}>
                  {copied === b.name ? t("已复制") : t("复制分支名")}
                </button>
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
        <span className={styles.gvToolbarTitle}>{t("分支")}</span>
        <span className={styles.gvToolbarSpacer} />
        <RefreshButton
          loading={loading}
          onRefresh={() => {
            setLoading(true);
            onRefresh();
          }}
        />
      </div>
      <OpError text={opError !== "" ? opError : branches !== null ? error : ""} />
      {renderList()}
    </div>
  );
}
