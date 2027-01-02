import { useEffect, useState } from "react";
import { useT } from "../i18n";
import type { DashData, Thread } from "../types";
import { formatRunningFor, formatUsageCompact } from "../utils/dashFormat";
import { superDotOf } from "../utils/superThread";
import PixelTree from "./PixelTree";
import { shell } from "./shellClasses";

// Super Tree dash card（侧栏底部大卡，mock 第五版）：头点进总管对话；三格大数字
// 运行中/等你决策/收件箱；运行中列表只列 Thread（SubThread 折进父标 +N子、带运行时长，
// 点标题跳转）；等你决策列表点跳转；底部今日完成/失败/用量。
// 数据来自 GET /api/dash 全量聚合（useDash），不依赖前端展开了哪些 Branch。
const RUNNING_CAP = 6;
const WAITING_CAP = 4;

interface Props {
  superThread: Thread;
  dash: DashData | null;
  inboxCount: number;
  selected: boolean;
  onSelectThread: (id: string, branchId?: string) => void;
  onOpenInbox: () => void;
}

export default function SuperDash({ superThread, dash, inboxCount, selected, onSelectThread, onOpenInbox }: Props) {
  const t = useT();
  // 运行时长每 20s 刷新一次（纯展示时钟，不拉数据）。
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 20_000);
    return () => window.clearInterval(id);
  }, []);

  const dot = superDotOf(superThread);
  const dotClass =
    dot === "waiting"
      ? shell.isWaiting
      : dot === "failed"
        ? shell.isFailed
        : dot === "running"
          ? shell.isRunning
          : shell.isUnread;
  const dotLabel = !dot
    ? ""
    : dot === "waiting"
      ? superThread.needsUser
        ? t("等你决策")
        : t("已暂停，等你恢复")
      : dot === "failed"
        ? t("未读：失败")
        : dot === "unread"
          ? t("未读：已完成")
          : t("运行中");
  const treeState =
    superThread.status === "failed" || superThread.status === "archived"
      ? "bare"
      : superThread.status === "succeeded"
        ? "fruit"
        : "normal";

  const running = dash?.running ?? [];
  const waiting = dash?.waiting ?? [];
  const today = dash?.today;

  return (
    <div className={`${shell.dashCard}${selected ? ` ${shell.active}` : ""}`}>
      <button
        type="button"
        className={shell.dashHead}
        onClick={() => onSelectThread(superThread.id)}
        aria-current={selected ? true : undefined}
        title={`${superThread.title || "Super Tree"}\n${t("总管 · 调度全部 Branch")}${dotLabel ? `\n${dotLabel}` : ""}`}
      >
        <span className={shell.superTree} aria-hidden="true">
          <PixelTree
            kind="oak"
            scale={2.8}
            state={treeState}
            growth={superThread.status === "running"}
            slowGrowth={superThread.status === "running"}
          />
        </span>
        <span className={shell.superText}>
          <span className={shell.superName}>{superThread.title || "Super Tree"}</span>
          <span className={shell.superSub}>{t("总管 · 调度全部 Branch")}</span>
        </span>
        {dot === "waiting" ? (
          <span className={shell.waitingBadge} title={dotLabel}>{t("等你")}</span>
        ) : dot ? (
          <span className={`${shell.superDot} ${dotClass}`} role="img" title={dotLabel} aria-label={dotLabel} />
        ) : null}
      </button>

      <div className={shell.dashStats}>
        <div className={shell.dashStat}>
          <span className={`${shell.dashStatNum} text-moss`}>{running.length}</span>
          <span className={shell.dashStatLabel}>{t("运行中")}</span>
        </div>
        <div className={`${shell.dashStat}${waiting.length > 0 ? " bg-waiting-bg" : ""}`}>
          <span className={`${shell.dashStatNum} text-waiting`}>{waiting.length}</span>
          <span className={shell.dashStatLabel}>{t("等你决策")}</span>
        </div>
        <button
          type="button"
          className={`${shell.dashStat} ${shell.dashStatBtn}`}
          onClick={onOpenInbox}
          title={t("收件箱（{n} 条未读）", { n: inboxCount })}
          aria-label={t("收件箱（{n} 条未读）", { n: inboxCount })}
        >
          <span className={`${shell.dashStatNum} text-accent`}>{inboxCount}</span>
          <span className={shell.dashStatLabel}>{t("收件箱")}</span>
        </button>
      </div>

      {running.length > 0 && (
        <div className={shell.dashSection}>
          <div className={shell.dashSectionTitle}>{t("运行中（Thread，Sub 算在 Thread 上）")}</div>
          {running.slice(0, RUNNING_CAP).map((row) => (
            <button
              key={row.id}
              type="button"
              className={shell.dashRow}
              onClick={() => onSelectThread(row.id, row.branchId || undefined)}
              title={row.title || row.id}
            >
              <span className={`${shell.statusCountDot} bg-moss`} aria-hidden="true" />
              <span className={shell.dashRowTitle}>{row.title || row.id}</span>
              {row.runningKids ? (
                <span className={shell.dashKids} title={t("{n} 个 SubThread，{r} 个运行中", { n: row.runningKids, r: row.runningKids })}>
                  +{t("{n}子", { n: row.runningKids })}
                </span>
              ) : null}
              <span className={shell.dashRowMeta}>{formatRunningFor(row.startedAt, nowMs)}</span>
            </button>
          ))}
          {running.length > RUNNING_CAP && (
            <div className={shell.dashMore}>{t("还有 {n} 个运行中", { n: running.length - RUNNING_CAP })}</div>
          )}
        </div>
      )}

      {waiting.length > 0 && (
        <div className={shell.dashSection}>
          <div className={shell.dashSectionTitle}>{t("等你决策")}</div>
          {waiting.slice(0, WAITING_CAP).map((row) => (
            <button
              key={row.id}
              type="button"
              className={shell.dashRow}
              onClick={() => onSelectThread(row.id, row.branchId || undefined)}
              title={row.title || row.id}
            >
              <span className={`${shell.statusCountDot} bg-waiting`} aria-hidden="true" />
              <span className={shell.dashRowTitle}>{row.title || row.id}</span>
              <span className={`${shell.dashRowMeta} text-waiting`}>{t("去看看")} →</span>
            </button>
          ))}
          {waiting.length > WAITING_CAP && (
            <div className={shell.dashMore}>{t("还有 {n} 个等你决策", { n: waiting.length - WAITING_CAP })}</div>
          )}
        </div>
      )}

      {today && (
        <div className={shell.dashToday}>
          {t("今日完成 {done} · 失败 {failed} · 用量 {usage}", {
            done: today.succeeded,
            failed: today.failed,
            usage: formatUsageCompact(today.usageTokens),
          })}
        </div>
      )}
    </div>
  );
}
