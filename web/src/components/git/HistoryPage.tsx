import { useEffect, useState } from "react";
import { getGitCommit, getGitCommitDiff, getGitHistory, gitCommitImageUrl, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { log } from "../../log";
import type { GitCommitDetail, GitFileDiff, GitHistory, GitRef } from "../../types";
import { formatTimeLong } from "../../utils/time";
import { Icon } from "../icons";
import { DiffBody } from "./DiffLines";
import styles from "./git.module.css";
import { Hint, OpError, PaneResizer, RefreshButton, StatPair, useIsCompact } from "./shared";

// 「历史」页：左提交列表（筛选 + refs 徽标），右提交详情（message + 文件列 + 选中文件 diff）。
// 提交图 lane 不做绘制：只保留 refs 徽标与列表，避免为此引入图形依赖。

const REF_KIND_CLASS: Record<GitRef["kind"], string> = {
  branch: styles.gvRefBranch,
  remote: styles.gvRefRemote,
  tag: styles.gvRefTag,
  head: styles.gvRefHead,
};

function RefBadge({ r }: { r: GitRef }) {
  const cls = `${styles.gvRef} ${REF_KIND_CLASS[r.kind]}${r.current ? ` ${styles.isCurrent}` : ""}`;
  return (
    <span className={cls} title={r.target}>
      {r.name}
    </span>
  );
}

export default function HistoryPage({
  threadId,
  tick,
  wrap,
  paneWidth,
  onPaneWidth,
  onRefresh,
}: {
  threadId: string;
  tick: number;
  wrap: boolean;
  paneWidth: number;
  onPaneWidth: (w: number) => void;
  onRefresh: () => void;
}) {
  const t = useT();
  const compact = useIsCompact();
  const [history, setHistory] = useState<GitHistory | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [query, setQuery] = useState("");
  const [selectedId, setSelectedId] = useState("");
  const [detail, setDetail] = useState<{ id: string; value?: GitCommitDetail; error?: string } | null>(null);
  const [selectedFile, setSelectedFile] = useState("");
  const [fileDiff, setFileDiff] = useState<{ key: string; value?: GitFileDiff; error?: string } | null>(null);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitHistory(threadId)
      .then((h) => {
        if (!current()) return;
        setHistory(h);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.history_failed", "提交历史加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  useEffect(() => {
    if (selectedId === "") return;
    let cancelled = false;
    getGitCommit(threadId, selectedId)
      .then((d) => {
        if (!cancelled) setDetail({ id: selectedId, value: d });
      })
      .catch((e) => {
        if (cancelled) return;
        log.warn("git_view.commit_failed", "提交详情加载失败 rev=" + selectedId, e);
        setDetail({ id: selectedId, error: toErrorMessage(e) });
      });
    return () => {
      cancelled = true;
    };
  }, [threadId, selectedId, tick]);

  const detailValue = detail?.id === selectedId ? detail.value : undefined;
  const detailError = detail?.id === selectedId ? detail.error : undefined;
  const selectedFileEntry = detailValue?.files.find((f) => f.path === selectedFile) ?? null;
  const selFilePath = selectedFileEntry?.path ?? "";
  const selFileOld = selectedFileEntry?.oldPath ?? "";

  useEffect(() => {
    if (selectedId === "" || selFilePath === "") return;
    const key = `${selectedId}:${selFilePath}`;
    let cancelled = false;
    getGitCommitDiff(threadId, selectedId, selFilePath, selFileOld === "" ? undefined : selFileOld)
      .then((d) => {
        if (!cancelled) setFileDiff({ key, value: d });
      })
      .catch((e) => {
        if (cancelled) return;
        log.warn("git_view.commit_diff_failed", "提交文件差异加载失败 path=" + selFilePath, e);
        setFileDiff({ key, error: toErrorMessage(e) });
      });
    return () => {
      cancelled = true;
    };
  }, [threadId, selectedId, selFilePath, selFileOld, tick]);

  const entries = history?.entries ?? [];
  const refs = history?.refs ?? [];
  const refsFor = (id: string) => refs.filter((r) => r.target === id);
  const q = query.trim().toLowerCase();
  const shown = entries.filter(
    (e) =>
      q === "" ||
      e.subject.toLowerCase().includes(q) ||
      e.author.toLowerCase().includes(q) ||
      e.id.toLowerCase().includes(q) ||
      e.shortId.toLowerCase().includes(q),
  );

  const selectCommit = (id: string) => {
    setSelectedId(id);
    setSelectedFile("");
  };

  const renderList = () => {
    if (error !== "" && !history) return <Hint text={error} />;
    if (!history) return <Hint text={t("加载中…")} />;
    if (entries.length === 0) return <Hint text={t("暂无提交")} />;
    if (shown.length === 0) return <Hint text={t("没有匹配的提交")} />;
    return (
      <div className={styles.gvList}>
        {shown.map((entry) => {
          const selected = entry.id === selectedId;
          const entryRefs = refsFor(entry.id);
          return (
            <div
              key={entry.id}
              className={selected ? `${styles.gvRow} ${styles.gvHistoryRow} ${styles.isSelected}` : `${styles.gvRow} ${styles.gvHistoryRow}`}
              role="button"
              tabIndex={0}
              onClick={() => selectCommit(entry.id)}
              onKeyDown={(e) => {
                if (e.key !== "Enter" && e.key !== " ") return;
                e.preventDefault();
                selectCommit(entry.id);
              }}
            >
              <div className={styles.gvHistoryTop}>
                {entryRefs.slice(0, 3).map((r) => (
                  <RefBadge key={`${r.kind}:${r.name}`} r={r} />
                ))}
                <span className={styles.gvHistorySubject}>{entry.subject}</span>
              </div>
              <div className={styles.gvHistoryMeta}>
                <span className={styles.gvHistoryHash}>{entry.shortId}</span>
                <span className={styles.gvHistoryAuthor}>{entry.author}</span>
                <time className={styles.gvHistoryDate} dateTime={entry.date} title={entry.date}>
                  {formatTimeLong(entry.date)}
                </time>
              </div>
            </div>
          );
        })}
      </div>
    );
  };

  const listPane = (
    <div className={`${styles.gvPane} ${styles.gvPaneList}`} style={compact ? undefined : { width: paneWidth }}>
      <div className={styles.gvToolbar}>
        <input
          className={styles.gvInput}
          placeholder={t("筛选提交")}
          aria-label={t("筛选提交")}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && !e.nativeEvent.isComposing) setQuery("");
          }}
        />
        <RefreshButton
          loading={loading}
          onRefresh={() => {
            setLoading(true);
            onRefresh();
          }}
        />
      </div>
      <OpError text={history ? error : ""} />
      {renderList()}
      {compact ? null : <PaneResizer width={paneWidth} onWidth={onPaneWidth} />}
    </div>
  );

  const fileDiffKey = `${selectedId}:${selFilePath}`;
  const shownDiff = fileDiff?.key === fileDiffKey ? fileDiff.value : undefined;
  const imageUrls = shownDiff?.image
    ? {
        ...(shownDiff.image.old
          ? {
              old: gitCommitImageUrl(threadId, selectedId, "old", selFilePath, selFileOld || undefined, shownDiff.image.old.version),
            }
          : {}),
        ...(shownDiff.image.new
          ? {
              new: gitCommitImageUrl(threadId, selectedId, "new", selFilePath, selFileOld || undefined, shownDiff.image.new.version),
            }
          : {}),
      }
    : undefined;
  const detailPane = (
    <div className={`${styles.gvPane} ${styles.gvPaneDiff}`}>
      {selectedId === "" ? (
        <Hint text={t("选择一个提交查看详情")} />
      ) : (
        <>
          <div className={styles.gvToolbar}>
            {compact ? (
              <button
                type="button"
                className={styles.gvIconBtn}
                title={t("返回历史")}
                aria-label={t("返回历史")}
                onClick={() => setSelectedId("")}
              >
                <Icon name="arrow-left" size={14} />
              </button>
            ) : null}
            <span className={styles.gvToolbarTitle}>{detailValue?.summary.subject || t("提交详情")}</span>
            {refsFor(selectedId).slice(0, 3).map((r) => (
              <RefBadge key={`${r.kind}:${r.name}`} r={r} />
            ))}
          </div>
          {detailError ? (
            <Hint text={detailError} />
          ) : !detailValue ? (
            <Hint text={t("加载中…")} />
          ) : (
            <>
              <div className={styles.gvCommitMeta}>
                <span className={styles.gvCommitHash}>{detailValue.summary.shortId}</span>
                <span className={styles.gvCommitFullhash} title={t("完整 hash")}>
                  {detailValue.summary.id}
                </span>
                <span className={styles.gvToolbarSpacer} />
                <span>{detailValue.summary.author}</span>
                <time dateTime={detailValue.summary.date} title={detailValue.summary.date}>
                  {formatTimeLong(detailValue.summary.date)}
                </time>
              </div>
              <div className={styles.gvCommitBody}>
                {detailValue.body.trim() === "" ? detailValue.summary.subject : detailValue.body}
              </div>
              <div className={styles.gvCommitSplit}>
                <div className={styles.gvCommitFilecol}>
                  <div className={styles.gvCommitFilesbar}>{t("{n} 个文件变更", { n: detailValue.files.length })}</div>
                  {detailValue.files.length === 0 ? (
                    <Hint text={t("没有变更文件")} />
                  ) : (
                    <div className={styles.gvList}>
                      {detailValue.files.map((f) => (
                        <div
                          key={f.path}
                          className={f.path === selectedFile ? `${styles.gvRow} ${styles.gvFileRow} ${styles.isSelected}` : `${styles.gvRow} ${styles.gvFileRow}`}
                          role="button"
                          tabIndex={0}
                          onClick={() => setSelectedFile(f.path)}
                          onKeyDown={(e) => {
                            if (e.key !== "Enter" && e.key !== " ") return;
                            e.preventDefault();
                            setSelectedFile(f.path);
                          }}
                        >
                          <span className={styles.gvFilePath} title={f.oldPath ? t("{old} → {path}", { old: f.oldPath, path: f.path }) : f.path}>
                            {f.oldPath ? t("{old} → {path}", { old: f.oldPath, path: f.path }) : f.path}
                          </span>
                          {f.binary ? (
                            <span className={styles.gvStat}>{t("二进制")}</span>
                          ) : (
                            <StatPair insertions={f.insertions} deletions={f.deletions} />
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
                <div className={styles.gvCommitDiffcol}>
                  {selectedFileEntry ? (
                    <>
                      <div className={styles.gvToolbar}>
                        <span className={styles.gvToolbarPath} title={selectedFile}>
                          {selFileOld === "" ? selFilePath : t("{old} → {path}", { old: selFileOld, path: selFilePath })}
                        </span>
                        {selectedFileEntry.binary ? null : (
                          <StatPair
                            insertions={selectedFileEntry.insertions}
                            deletions={selectedFileEntry.deletions}
                          />
                        )}
                      </div>
                      <DiffBody
                        file={shownDiff}
                        error={fileDiff?.key === fileDiffKey ? fileDiff.error : undefined}
                        wrap={wrap}
                        imageUrls={imageUrls}
                      />
                    </>
                  ) : (
                    <Hint text={t("选择一个文件以查看差异")} />
                  )}
                </div>
              </div>
            </>
          )}
        </>
      )}
    </div>
  );

  return (
    <div className={styles.gvSplit}>
      {compact ? (
        selectedId !== "" ? (
          detailPane
        ) : (
          listPane
        )
      ) : (
        <>
          {listPane}
          {detailPane}
        </>
      )}
    </div>
  );
}
