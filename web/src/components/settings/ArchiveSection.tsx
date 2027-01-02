// 设置页归档管理：已归档 Thread 按 Branch 分组（保持 Branch 顺序），可搜索、可折叠、逐条取消归档。
// 归档面板从侧栏搬到这里，侧栏因此只剩树 + 底部 dock（收件箱 chip 与 Super Tree 总管入口）。
import { useMemo, useState, type JSX } from "react";
import { branchPath, groupKids } from "../../hooks/useSidebarTree";
import { useT } from "../../i18n";
import type { Branch, Thread, ThreadKind } from "../../types";
import { ThreadIcon } from "../ThreadIcon";
import { Icon } from "../icons";
import { ui } from "../primitives";
import { groupArchivedThreads } from "./archiveGroups";

interface Props {
  branches: Branch[];
  archivedThreads: Thread[];
  /** 全量 Thread（含活跃）：孤儿归档 SubThread 的父标题可能还在活跃树里。缺省回落到归档列表。 */
  allThreads?: Thread[];
  onUnarchive: (id: string) => void;
  /** 取消归档已归档 Branch（只恢复 Branch 自身，其下 Thread 保持归档）。 */
  onUnarchiveBranch: (id: string) => void;
}

/** 工种徽标降档：1 字符 + 现有 badge 变体分色，完整工种走 title/aria-label（与侧栏行同口径）。 */
const KIND_BADGE: Record<ThreadKind, { short: string; variant: string }> = {
  worker: { short: "W", variant: ui.isWarn },
  explorer: { short: "E", variant: ui.isAccent },
  reviewer: { short: "R", variant: ui.isBadgeDanger },
  super: { short: "S", variant: ui.isOk },
};

export default function ArchiveSection({ branches, archivedThreads, allThreads, onUnarchive, onUnarchiveBranch }: Props) {
  const t = useT();
  const [query, setQuery] = useState("");
  // 折叠组仅会话内存，空集 = 全展开（与旧侧栏归档分组同口径）。
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const groups = useMemo(
    () => groupArchivedThreads(branches, archivedThreads, query),
    [branches, archivedThreads, query],
  );
  const lookupSource = allThreads ?? archivedThreads;

  const toggleGroup = (key: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (prev.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const renderRow = (thread: Thread, byParent: Map<string, Thread[]>, groupIds: Set<string>, canUnarchive: boolean): JSX.Element => {
    const kids = byParent.get(thread.id) ?? [];
    const name = thread.title || thread.id;
    const isSub = !!thread.parentThreadId;
    // 父不在本组（父子被拆到不同归档态/不同 Branch）时把父标题补在行上，避免 SubThread 变孤儿。
    const parentHint = (() => {
      if (!thread.parentThreadId || groupIds.has(thread.parentThreadId)) return undefined;
      const parent = lookupSource.find((x) => x.id === thread.parentThreadId);
      return parent ? parent.title || parent.id : undefined;
    })();
    return (
      <div key={thread.id}>
        <div className="flex min-w-0 items-center gap-2 rounded-md px-2 py-1 hover:bg-hover">
          <span className="inline-flex size-4 shrink-0 items-center justify-center" role="img" aria-label={thread.status}>
            <ThreadIcon status={thread.status} />
          </span>
          <span className="min-w-0 flex-1 truncate text-sm leading-5 text-ink" title={name}>
            {name}
          </span>
          {parentHint && <span className="inline-flex h-5 shrink-0 items-center text-2xs leading-none whitespace-nowrap text-dim">{t("父：{parentHint}", { parentHint })}</span>}
          {isSub && (
            <span
              className={`${ui.badge} ${ui.isSquare} ${KIND_BADGE[thread.kind].variant}`}
              role="img"
              aria-label={t("工种 {kind}", { kind: thread.kind })}
              title={t("工种：{kind}", { kind: thread.kind })}
            >
              {KIND_BADGE[thread.kind].short}
            </span>
          )}
          <button
            type="button"
            className={`${ui.btn} ${ui.isGhost}`}
            aria-label={
              canUnarchive
                ? t("取消归档 {name}", { name })
                : t("先取消归档 Branch 再恢复 Thread：{name}", { name })
            }
            title={canUnarchive ? undefined : t("先取消归档 Branch 再恢复 Thread")}
            disabled={!canUnarchive}
            onClick={() => onUnarchive(thread.id)}
          >
            {t("取消归档")}
          </button>
        </div>
        {kids.length > 0 && (
          <div className="ml-[9px] flex min-w-0 flex-col gap-0.5 border-l border-line pl-[6px]">{kids.map((k) => renderRow(k, byParent, groupIds, canUnarchive))}</div>
        )}
      </div>
    );
  };

  return (
    <section className={ui.setSection} aria-label={t("归档管理")}>
      <div className={ui.setSectionHead}>
        <h3 className={ui.setH}>{t("归档管理")}</h3>
      </div>
      <p className={ui.setNote}>{t("已归档的 Branch 与 Thread 不在侧栏显示，可在这里取消归档。取消归档 Branch 只恢复 Branch 自身，其下 Thread 保持归档。")}</p>
      <input
        className={ui.setInput}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        placeholder={t("搜索归档 Branch/Thread…")}
        aria-label={t("搜索归档 Branch/Thread…")}
      />
      {groups.length === 0 ? (
        <div className={ui.setEmpty}>{query.trim() !== "" ? t("无匹配的归档内容") : t("暂无归档内容")}</div>
      ) : (
        <div className="flex min-w-0 flex-col gap-2">
          {groups.map((g) => {
            const groupCollapsed = collapsed.has(g.key);
            const { byParent, topLevel } = groupKids(g.threads);
            const groupIds = new Set(g.threads.map((x) => x.id));
            const archivedBranch = g.branch?.archived ? g.branch : undefined;
            // 已归档 Branch 下的 Thread 不能单条取消归档（单条恢复后分支仍在归档态，活跃树里看不见）：
            // 先取消归档 Branch，再逐条恢复。
            const canUnarchive = archivedBranch === undefined;
            return (
              <div key={g.key}>
                <div className="flex min-w-0 items-center gap-1">
                  <button
                    type="button"
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-1 rounded-md border-none bg-transparent px-2 py-1 text-left font-[inherit] text-sm text-ink hover:bg-hover"
                    aria-expanded={!groupCollapsed}
                    title={g.branch ? branchPath(g.branch) : undefined}
                    onClick={() => toggleGroup(g.key)}
                  >
                    <span className={`inline-flex shrink-0 items-center justify-center text-dim transition-transform duration-[var(--tree-duration)] ease-[var(--tree-ease)] ${groupCollapsed ? "" : "rotate-90"}`} aria-hidden="true">
                      <Icon name="chevron-right" />
                    </span>
                    <span className="min-w-0 flex-1 truncate font-semibold">{g.label}</span>
                    <span className={`${ui.badge} ${ui.isNeutral}`}>{g.threads.length}</span>
                  </button>
                  {archivedBranch && (
                    <button
                      type="button"
                      className={`${ui.btn} ${ui.isGhost}`}
                      aria-label={t("取消归档 Branch {name}", { name: g.label })}
                      onClick={() => onUnarchiveBranch(archivedBranch.id)}
                    >
                      {t("取消归档")}
                    </button>
                  )}
                </div>
                {!groupCollapsed && topLevel.length > 0 && (
                  <div className="ml-[9px] flex min-w-0 flex-col gap-0.5 border-l border-line pl-[6px]">
                    {topLevel.map((th) => renderRow(th, byParent, groupIds, canUnarchive))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
