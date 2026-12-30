import { useEffect, useRef } from "react";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { branchPath } from "../hooks/useSidebarTree";
import { getLocale, useT } from "../i18n";
import type { Branch, Thread } from "../types";
import { unreadCountText } from "../utils/unreadCount";
import ui from "./ui.module.css";
import shellStyles from "./shell.module.css";

interface Props {
  branches: Branch[];
  inbox: Thread[];
  /** popover 开合由宿主（App）持有：收起轨与移动端顶栏的收件箱入口也要能展开并打开它。 */
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSelectThread: (id: string) => void;
  onMarkSeen: (id: string) => void;
  onMarkAll: () => void;
}

// 线程 ID 的数值段（th_10 → 10）：与后端 domain.CompareThreadID 同口径的排序兜底。
function threadNum(id: string): number {
  const n = Number(id.replace(/^th_/, ""));
  return Number.isFinite(n) ? n : 0;
}

function doneTimeLabel(doneAt?: string): string {
  if (!doneAt) return "";
  const ms = Date.parse(doneAt);
  if (!Number.isFinite(ms)) return "";
  return new Date(ms).toLocaleTimeString(getLocale() === "zh" ? "zh-CN" : "en-US", {
    hour: "2-digit",
    minute: "2-digit",
  });
}

// 侧栏顶部收件箱 chip + popover：只展示后端未读终态结果（unread=true 的顶层 Thread）。
// 空列表不渲染 chip；Esc / 点外面关闭；条目跳转由 App 的 onSelectThread 负责展开/补拉未载入 Branch。
export default function InboxMenu({ branches, inbox, open, onOpenChange, onSelectThread, onMarkSeen, onMarkAll }: Props) {
  const t = useT();
  const rootRef = useRef<HTMLDivElement>(null);
  // 列表清空后 chip 自然消失，popover 同步不再渲染（不靠 effect 补 setState）。
  const effectiveOpen = open && inbox.length > 0;
  useEscapeKey(effectiveOpen, () => onOpenChange(false));

  useEffect(() => {
    if (!effectiveOpen) return;
    const onDown = (e: PointerEvent) => {
      if (e.target instanceof Node && !rootRef.current?.contains(e.target)) onOpenChange(false);
    };
    document.addEventListener("pointerdown", onDown, true);
    return () => document.removeEventListener("pointerdown", onDown, true);
  }, [effectiveOpen, onOpenChange]);

  if (inbox.length === 0) return null;
  // 后端已按 DoneAt 倒序；前端按同一口径再排一次，防多端到达的列表乱序。
  const sorted = [...inbox].sort((a, b) => {
    const ta = Date.parse(a.doneAt ?? "");
    const tb = Date.parse(b.doneAt ?? "");
    const aValid = Number.isFinite(ta);
    const bValid = Number.isFinite(tb);
    if (aValid && bValid && ta !== tb) return tb - ta;
    // 同刻兜底按 ID 数字倒序（与后端 CompareThreadID 同口径；字典序会把 th_10 排到 th_9 前）。
    return threadNum(b.id) - threadNum(a.id);
  });
  const count = unreadCountText(inbox.length);
  // chip 分两档：含失败才红，纯完成未读走 accent（红色只留给真失败，见 shell.module.css）。
  const hasFailed = inbox.some((item) => item.status === "failed");

  return (
    <div className={shellStyles.inboxWrap} ref={rootRef}>
      <button
        type="button"
        className={`${shellStyles.inboxChip}${hasFailed ? ` ${shellStyles.isFailed}` : ""}`}
        aria-expanded={effectiveOpen}
        aria-haspopup="dialog"
        aria-label={t("收件箱（{n} 条未读）", { n: inbox.length })}
        title={t("收件箱（{n} 条未读）", { n: inbox.length })}
        onClick={() => onOpenChange(!effectiveOpen)}
      >
        <span className={shellStyles.inboxChipDot} aria-hidden="true" />
        <span>{t("收件箱")}</span>
        <span className={shellStyles.inboxChipCount}>{count}</span>
      </button>
      {effectiveOpen && (
        <div className={shellStyles.inboxPopover} role="dialog" aria-label={t("收件箱")}>
          <div className={shellStyles.inboxPopoverHead}>
            <span>{t("收件箱")}</span>
            <span className={shellStyles.inboxPopoverCount}>{inbox.length}</span>
          </div>
          <div className={shellStyles.inboxList}>
            {[...sorted.filter((i) => i.status === "failed"), ...sorted.filter((i) => i.status !== "failed")].map((item, idx, arr) => {
              const showHead = idx === 0 || (arr[idx - 1].status === "failed") !== (item.status === "failed");
              const branch = branches.find((b) => b.id === item.branchId);
              const path = branch ? branchPath(branch) : "";
              const failed = item.status === "failed";
              const badge = failed ? t("失败") : t("已完成");
              const time = doneTimeLabel(item.doneAt);
              return (
                <div key={item.id}>
                {showHead && (
                  <div className={`${shellStyles.inboxGroupHead}${item.status === "failed" ? ` ${shellStyles.isFailed}` : ""}`}>
                    {item.status === "failed" ? t("失败") : t("已完成")}
                  </div>
                )}
                <div className={shellStyles.inboxItem}>
                  <button
                    type="button"
                    className={shellStyles.inboxItemMain}
                    title={`${item.title || item.id}\n${path}\n${badge}${time ? ` · ${time}` : ""}`}
                    onClick={() => {
                      onOpenChange(false);
                      onSelectThread(item.id);
                    }}
                  >
                    <span className={shellStyles.inboxItemTitle}>{item.title || item.id}</span>
                    <span className={shellStyles.inboxItemMeta}>
                      {path && <span className={shellStyles.inboxItemPath}>{path}</span>}
                      <span className={`${ui.badge} ${failed ? ui.isDanger : ui.isOk}`}>{badge}</span>
                      {time && <span className={shellStyles.inboxItemTime}>{time}</span>}
                    </span>
                  </button>
                  <button
                    type="button"
                    className={shellStyles.inboxItemSeen}
                    title={t("标记已读")}
                    aria-label={t("标记已读")}
                    onClick={() => onMarkSeen(item.id)}
                  >
                    <span aria-hidden="true">✓</span>
                  </button>
                </div>
                </div>
              );
            })}
          </div>
          <div className={shellStyles.inboxPopoverFoot}>
            <button type="button" className={`${ui.btn} ${ui.isGhost}`} onClick={() => onMarkAll()}>
              {t("全部已读")}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
