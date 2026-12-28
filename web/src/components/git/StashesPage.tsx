import { useState } from "react";
import { getGitStashes, gitStash, toErrorMessage, type GitStashAction } from "../../api/client";
import { useT } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { log } from "../../log";
import type { GitStash } from "../../types";
import { formatTimeLong } from "../../utils/time";
import { ConfirmBar, Hint, OpError, RefreshButton, useGitOp } from "./shared";
import styles from "./git.module.css";

// 「暂存」（Stash）页：暂存当前修改 + 逐条应用/应用并删除/删除（删除二次确认）。
export default function StashesPage({
  threadId,
  tick,
  onRefresh,
}: {
  threadId: string;
  tick: number;
  onRefresh: () => void;
}) {
  const t = useT();
  const [stashes, setStashes] = useState<GitStash[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [pendingDrop, setPendingDrop] = useState("");
  const { busy, opError, run } = useGitOp(threadId, onRefresh);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitStashes(threadId)
      .then((list) => {
        if (!current()) return;
        setStashes(list);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.stashes_failed", "Stash 列表加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  const act = (action: GitStashAction, selector?: string) =>
    void run(() => gitStash(threadId, action, selector), "git_view.stash_failed");

  const renderList = () => {
    if (error !== "" && stashes === null) return <Hint text={error} />;
    if (stashes === null) return <Hint text={t("加载中…")} />;
    if (stashes.length === 0) return <Hint text={t("暂无 Stash")} />;
    return (
      <div className={styles.gvList}>
        {stashes.map((s) => (
          <div className={`${styles.gvRow} ${styles.gvCardRow}`} key={s.selector}>
            <div className={styles.gvCardTop}>
              <span className={`${styles.gvCardTitle} ${styles.gvCardTitleAccent}`}>{s.selector}</span>
              <span className={styles.gvCardEllipsis} title={s.message}>
                {s.message}
              </span>
              <time className={styles.gvCardSub} dateTime={s.date} title={s.date}>
                {formatTimeLong(s.date)}
              </time>
            </div>
            <div className={styles.gvCardDetail}>
              <span className={`${styles.gvCardSub} ${styles.gvCardEllipsis}`} title={s.id}>
                {s.id}
              </span>
              <span className={styles.gvToolbarSpacer} />
              <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => act("apply", s.selector)}>
                {t("应用")}
              </button>
              <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => act("pop", s.selector)}>
                {t("应用并删除")}
              </button>
              <button
                type="button"
                className={`${styles.gvBtn} ${styles.isDanger}`}
                disabled={busy}
                onClick={() => setPendingDrop(s.selector)}
              >
                {t("删除")}
              </button>
            </div>
          </div>
        ))}
      </div>
    );
  };

  return (
    <div className={`${styles.gvPane} ${styles.gvPaneFull}`}>
      <div className={styles.gvToolbar}>
        <span className={styles.gvToolbarTitle}>{t("暂存")}</span>
        <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => act("push")}>
          {t("暂存当前修改")}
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
      {pendingDrop !== "" ? (
        <ConfirmBar title={t("确定删除这个 Stash？")} detail={pendingDrop}>
          <button type="button" className={styles.gvBtn} onClick={() => setPendingDrop("")}>
            {t("取消")}
          </button>
          <button
            type="button"
            className={`${styles.gvBtn} ${styles.isDangerSolid}`}
            disabled={busy}
            onClick={() => {
              const selector = pendingDrop;
              setPendingDrop("");
              act("drop", selector);
            }}
          >
            {t("删除")}
          </button>
        </ConfirmBar>
      ) : null}
      <OpError text={opError !== "" ? opError : stashes !== null ? error : ""} />
      {renderList()}
    </div>
  );
}
