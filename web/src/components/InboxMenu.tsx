import { Popover } from "@base-ui/react/popover";
import { Icon } from "./icons";
import { branchPath } from "../hooks/useSidebarTree";
import { getLocale, useT } from "../i18n";
import type { Branch, Thread } from "../types";
import { unreadCountText } from "../utils/unreadCount";
import { Badge, Button } from "./primitives";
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

// 侧栏顶部收件箱 chip + popover：展示后端「需要我处理」的顶层 Thread——
// 等你决策（needsUser，ask_user 挂起）置顶，其次未读失败、未读完成。
// 空列表不渲染 chip；Esc / 点外面关闭；条目跳转由 App 的 onSelectThread 负责展开/补拉未载入 Branch。
export default function InboxMenu({ branches, inbox, open, onOpenChange, onSelectThread, onMarkSeen, onMarkAll }: Props) {
  const t = useT();
  // 列表清空后 chip 自然消失，popover 同步不再渲染（不靠 effect 补 setState）。
  const effectiveOpen = open && inbox.length > 0;

  if (inbox.length === 0) return null;
  // 分组口径与后端 ListInbox 一致：等你决策（needsUser）最前、组内保持后端序（最早提问在前，
  // 摘要不带提问时刻，前端不重排）；其余按 DoneAt 倒序再排一次，防多端到达的列表乱序。
  const groupOf = (item: Thread): number => (item.needsUser ? 0 : item.status === "failed" ? 1 : 2);
  const sorted = [...inbox].sort((a, b) => {
    const ga = groupOf(a);
    const gb = groupOf(b);
    if (ga !== gb) return ga - gb;
    if (ga === 0) return 0; // 等你决策组内认后端序（stable sort 保序）
    const ta = Date.parse(a.doneAt ?? "");
    const tb = Date.parse(b.doneAt ?? "");
    const aValid = Number.isFinite(ta);
    const bValid = Number.isFinite(tb);
    if (aValid && bValid && ta !== tb) return tb - ta;
    // 同刻兜底按 ID 数字倒序（与后端 CompareThreadID 同口径；字典序会把 th_10 排到 th_9 前）。
    return threadNum(b.id) - threadNum(a.id);
  });
  const count = unreadCountText(inbox.length);
  // chip 分三档：含失败红，其次含等你决策走 waiting 紫，纯完成未读走 accent（红色只留给真失败）。
  const hasFailed = inbox.some((item) => item.status === "failed" && !item.needsUser);
  const hasWaiting = inbox.some((item) => item.needsUser);
  const chipLabel = hasWaiting
    ? t("收件箱（{n} 条待处理）", { n: inbox.length })
    : t("收件箱（{n} 条未读）", { n: inbox.length });

  return (
    <Popover.Root open={effectiveOpen} onOpenChange={onOpenChange}>
      <div className={shellStyles.inboxWrap}>
      <Popover.Trigger
        className={`${shellStyles.inboxChip}${hasFailed ? ` ${shellStyles.isFailed}` : hasWaiting ? ` ${shellStyles.isWaiting}` : ""}`}
        aria-label={chipLabel}
        title={chipLabel}
      >
        <span className={shellStyles.inboxChipDot} aria-hidden="true" />
        <span>{t("收件箱")}</span>
        <span className={shellStyles.inboxChipCount}>{count}</span>
      </Popover.Trigger>
      </div>
      <Popover.Portal>
        <Popover.Positioner side="top" align="start" sideOffset={4} className="z-40">
          <Popover.Popup className={shellStyles.inboxPopover} aria-label={t("收件箱")}>
          <div className={shellStyles.inboxPopoverHead}>
            <span>{t("收件箱")}</span>
            <span className={shellStyles.inboxPopoverCount}>{inbox.length}</span>
          </div>
          <div className={shellStyles.inboxList}>
            {sorted.map((item, idx, arr) => {
              const group = groupOf(item);
              const showHead = idx === 0 || groupOf(arr[idx - 1]) !== group;
              const branch = branches.find((b) => b.id === item.branchId);
              const path = branch ? branchPath(branch) : "";
              const failed = group === 1;
              const badge = group === 0 ? t("等你决策") : failed ? t("失败") : t("已完成");
              const time = group === 0 ? "" : doneTimeLabel(item.doneAt);
              return (
                <div key={item.id}>
                {showHead && (
                  <div className={`${shellStyles.inboxGroupHead}${group === 0 ? ` ${shellStyles.isWaiting}` : failed ? ` ${shellStyles.isFailed}` : ""}`}>
                    {badge}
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
                      <Badge tone={group === 0 ? "waiting" : failed ? "danger" : "ok"}>{badge}</Badge>
                      {time && <span className={shellStyles.inboxItemTime}>{time}</span>}
                    </span>
                  </button>
                  {/* 标已读只清未读、清不掉待答问题：纯等你决策条目不给这个钮，点条目去卡片回答。 */}
                  {item.unread && (
                    <button
                      type="button"
                      className={shellStyles.inboxItemSeen}
                      title={t("标记已读")}
                      aria-label={t("标记已读")}
                      onClick={() => onMarkSeen(item.id)}
                    >
                      <Icon name="check" size={14} />
                    </button>
                  )}
                </div>
                </div>
              );
            })}
          </div>
          <div className={shellStyles.inboxPopoverFoot}>
            <Button type="button" onClick={() => onMarkAll()}>
              {t("全部已读")}
            </Button>
          </div>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
