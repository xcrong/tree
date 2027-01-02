import { memo, useEffect, useRef, useState, type JSX } from "react";
import { useDash } from "../hooks/useDash";
import { useDeleteConfirmPopover } from "../hooks/useDeleteConfirmPopover";
import { useIsMobileViewport } from "../hooks/useIsMobileViewport";
import { useResizeHandle } from "../hooks/useResizeHandle";
import { branchPath, useSidebarTree } from "../hooks/useSidebarTree";
import { getLocale, t, useT } from "../i18n";
import type { Branch, Status, Thread, ThreadKind } from "../types";
import { BRANCHES_COLLAPSED_KEY, readString, writeString } from "../utils/appStorage";
import { superDotOf } from "../utils/superThread";
import { unreadCountText } from "../utils/unreadCount";
import { GrassBlock } from "./PixelBlock";
import InboxMenu from "./InboxMenu";
import PixelTree from "./PixelTree";
import SuperDash from "./SuperDash";
import { ThreadIcon } from "./ThreadIcon";
import { Icon } from "./icons";
import { ui } from "./primitives";
import { shell } from "./shellClasses";
import { stream } from "./streamClasses";

export { branchPath } from "../hooks/useSidebarTree";

const STATUS_DOT: Partial<Record<Status, string>> = {
  succeeded: stream.statusSucceeded,
  failed: stream.statusFailed,
  pending: stream.statusPending,
  paused: stream.statusPaused,
  suspended: stream.statusSuspended,
};

interface Props {
  /** Super Tree 总管摘要（底部 dock 入口唯一展示面；普通树/搜索/计数已由 App 过滤掉它）。缺省/空=启动降级无入口。 */
  superThread?: Thread | null;
  /** Branch 列表：森林文件树根节点，点切Branch；选中 Branch展开挂 Thread。 */
  branches: Branch[];
  /** 当前 Branch 下 Thread列表（含 SubThread，用 parentThreadId 区分）。 */
  threads: Thread[];
  /** 全量Thread（未做归档过滤），用于按 parentThreadId 链算级联删除的子孙数；缺省回落到 threads。 */
  allThreads?: Thread[];
  selectedBranchId: string;
  selectedThreadId: string;
  /** 选中 Thread；branchId 为 dash card 行自带的 Branch 提示（未载入 Branch 跳转先补拉）。 */
  onSelectThread: (id: string, branchId?: string) => void;
  /** 在指定 Branch 下新建 Thread（Branch 行 hover + / 空 Branch 行内入口）。 */
  onCreateThread: (branchId: string) => void;
  /** 展开的Branch 节点 id 集合（多个 Branch并存，互不干扰）。 */
  openBranchIds: string[];
  /** 展开/收起Branch 节点：纯节点操作，不碰主视图选中；首次展开由 App 懒加载该 Branch。 */
  onToggleBranch: (id: string) => void;
  /** 新建 Branch：打开远端文件夹浏览器，选定即建 Branch（标题取目录名）。 */
  onCreateBranch: () => void;
  /** 侧栏开合（收起只留 48px 图标轨）。 */
  sidebarOpen: boolean;
  onToggleSidebar: () => void;
  /** 展开态品牌行设置入口：收起轨藏品牌行故天然不露；回调与底栏旧齿轮同口径（App 开设置弹窗）。 */
  onOpenSettings: () => void;
  /** 有新版时在品牌行齿轮上打小红点（App 启动空闲 fetchVersion 结果），缺省不显。 */
  hasUpdate?: boolean;
  /** 更新下载百分比（SSE 进度）：非空时齿轮旁显百分比 pill 替代小红点。 */
  updatePercent?: number | null;
  /** 侧栏当前宽度（展开态 px，App 落盘记忆）；onResize 拖拽/双击重置时回调，App 负责 clamp。 */
  sidebarWidth: number;
  onResizeSidebar: (width: number) => void;
  onDelete: (id: string) => void;
  onDeleteBranch: (id: string) => void;
  /** 归档 Branch（Branch 行恒在活跃树，方向只会是归档；级联归档其下整棵子树并收起展开态）。 */
  onArchiveBranch: (id: string, archived: boolean) => void;
  onArchive: (id: string, archived: boolean) => void;
  /** 已归档份（App 经 partitionArchived 派生）；活跃 threads 恒不含归档。 */
  archivedThreads: Thread[];
  /** 后端未读终态结果（GET /api/inbox），仅顶层 Thread；空则不渲染收件箱 chip。 */
  inbox: Thread[];
  /** 收件箱 popover 开合（App 持有：收起轨与移动端顶栏的收件箱入口也能展开并打开它）。 */
  inboxOpen: boolean;
  onInboxOpenChange: (open: boolean) => void;
  onMarkSeen: (id: string) => void;
  onMarkAll: () => void;
}

/** 在途标识的入参：WakeQueue 条数 + running 后台 exec 条数（后端 0 省略，缺省按 0）。 */
interface InflightCounts {
  wakeQueueCount?: number;
  runningBgJobs?: number;
}

/**
 * 在途呼吸灯的无障碍标题（Thread 行状态图标右上角黄灯；Branch 行不聚合）。
 * 两者皆为 0/缺省回 null（不亮灯）；行内不占文字宽度，完整语义走 title / aria-label。
 */
function inflightChip(counts: InflightCounts): string | null {
  const waking = counts.wakeQueueCount ?? 0;
  const bg = counts.runningBgJobs ?? 0;
  if (waking <= 0 && bg <= 0) return null;
  const hints: string[] = [];
  if (waking > 0) hints.push(t("{n} 条唤醒回调排队等父空闲", { n: waking }));
  if (bg > 0) hints.push(t("{n} 个后台命令运行中", { n: bg }));
  // 分隔符跟 locale 走：英文里拼中文逗号会成中英混排。
  return t("在途：{hints}", { hints: hints.join(getLocale() === "zh" ? "，" : ", ") });
}

/** 侧栏拖拽宽度：默认 260px，上下限 180–480px，App 落盘记忆。 */
const DEFAULT_SIDEBAR_WIDTH = 260;
const MIN_SIDEBAR_WIDTH = 180;
const MAX_SIDEBAR_WIDTH = 480;

export function clampSidebarWidth(w: number): number {
  // w<=0 只来自未存过（""→Number=0），回默认宽度而不是下限：从未拖过不该一上来就最窄。
  if (!Number.isFinite(w) || w <= 0) return DEFAULT_SIDEBAR_WIDTH;
  return Math.min(MAX_SIDEBAR_WIDTH, Math.max(MIN_SIDEBAR_WIDTH, Math.round(w)));
}

function label(thread: Thread): string {
  const tag = !thread.parentThreadId ? "Thread" : "SubThread";
  const kind = thread.kind ? ` · ${thread.kind}` : "";
  return `${tag}${kind}`;
}

/** 工种徽标降档：1 字符 + 现有 badge 变体分色，完整工种走 title/aria-label（颜色不作唯一信号）。
 * super 只为全量映射完备（置顶入口不用徽标、普通树已过滤掉它，实际不会渲染到）。 */
const KIND_BADGE: Record<ThreadKind, { short: string; variant: string }> = {
  worker: { short: "W", variant: ui.isWarn },
  explorer: { short: "E", variant: ui.isAccent },
  reviewer: { short: "R", variant: ui.isBadgeDanger },
  super: { short: "S", variant: ui.isOk },
};

export default memo(function Sidebar({
  superThread,
  branches,
  threads,
  allThreads,
  selectedBranchId,
  selectedThreadId,
  onSelectThread,
  onCreateThread,
  onCreateBranch,
  openBranchIds,
  onToggleBranch,
  onDelete,
  onDeleteBranch,
  onArchiveBranch,
  onArchive,
  archivedThreads,
  inbox,
  inboxOpen,
  onInboxOpenChange,
  onMarkSeen,
  onMarkAll,
  onToggleSidebar,
  onOpenSettings,
  hasUpdate = false,
  updatePercent = null,
  sidebarOpen,
  sidebarWidth,
  onResizeSidebar,
}: Props) {
  const t = useT();
  const sidebarRef = useRef<HTMLElement>(null);
  const isMobile = useIsMobileViewport();
  const mobileDrawerOpen = isMobile && sidebarOpen;
  // 移动抽屉模态化：打开时聚焦侧栏、Tab 锁在抽屉内、Esc 关闭，关闭后焦点还给顶栏入口。
  useEffect(() => {
    if (!mobileDrawerOpen) return;
    const el = sidebarRef.current;
    if (!el) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.isComposing && e.keyCode !== 229) {
        e.preventDefault();
        onToggleSidebar();
        return;
      }
      if (e.key !== "Tab") return;
      const list = Array.from(
        el.querySelectorAll<HTMLElement>(
          'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
        ),
      ).filter((x) => x.getClientRects().length > 0);
      if (list.length === 0) {
        e.preventDefault();
        el.focus();
        return;
      }
      const first = list[0];
      const last = list[list.length - 1];
      const ae = document.activeElement;
      const inside = ae instanceof Node && el.contains(ae) && ae !== el;
      if (e.shiftKey) {
        if (!inside || ae === first) {
          e.preventDefault();
          last.focus();
        }
      } else if (!inside || ae === last) {
        e.preventDefault();
        first.focus();
      }
    };
    el.focus({ preventScroll: true });
    document.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("keydown", onKeyDown, true);
      const opener = document.querySelector<HTMLElement>(".mobile-nav-btn");
      if (opener?.isConnected) opener.focus({ preventScroll: true });
    };
  }, [mobileDrawerOpen, onToggleSidebar]);
  // dash 聚合（后端全量真相）：Branch 状态计数 + 底部 Super Tree dash card 共用；
  // SSE 驱动的 branches/threads/inbox 变化防抖刷新，hook 内另有 30s 兜底轮询。
  const dash = useDash([branches, threads, inbox, superThread?.status, superThread?.needsUser]);
  const dashBranchCounts = new Map((dash?.branches ?? []).map((c) => [c.id, c]));
  const dashRunningTotal = dash?.running.length ?? 0;
  const dashWaitingTotal = dash?.waiting.length ?? 0;
  // Branches 区整体折叠：汇总行状态计数折叠时仍可见（全折叠也知道谁在跑）。
  const [branchesCollapsed, setBranchesCollapsed] = useState(() => readString(BRANCHES_COLLAPSED_KEY) === "1");
  const toggleBranchesCollapsed = () => {
    setBranchesCollapsed((v) => {
      writeString(BRANCHES_COLLAPSED_KEY, v ? "0" : "1");
      return !v;
    });
  };
  const tree = useSidebarTree({ branches, threads });
  const del = useDeleteConfirmPopover({
    sidebarRef,
    selectedThreadId,
    sidebarOpen,
    threads,
    allThreads,
    branches,
    archivedThreads,
  });
  // 右缘拖拽改宽：pointer capture 锁在把手上，move 按起始偏移算宽，up/cancel 收尾。
  const { handleResizeDown, handleResizeMove, endResize, handleResizeKeyDown } = useResizeHandle({
    edge: "right",
    getWidth: () => sidebarWidth,
    onResize: onResizeSidebar,
    enabled: sidebarOpen,
  });

  const {
    collapsed,
    toggle,
    groupKids,
    byBranch,
    searchOpen,
    setSearchOpen,
    query,
    setQuery,
    searching,
    filteredByBranch,
    visibleBranches,
  } = tree;
  const { popoverRef, armedValid, isConfirming, armThread, armBranch, disarm, deleteTitle, deleteBranchTitle } = del;

  const renderNode = (thread: Thread, byParent: Map<string, Thread[]>, parentHint?: string): JSX.Element => {
    const kids = byParent.get(thread.id) ?? [];
    const isCollapsed = collapsed.has(thread.id);
    const archived = thread.status === "archived";
    const running = thread.status === "running";
    // SubThread 禁开子：行内无开子入口，开子只走 agent 的 spawn 工具调用。
    const isSub = !!thread.parentThreadId;
    // 直接SubThread 中处于 running 的数量，供行元信息展示。
    const runningKids = kids.filter((k) => k.status === "running").length;
    // 行元信息的完整文案：可见部分压成「N子·K」，这里给 title 与读屏 sr-only 共用。
    const kidsHint = kids.length > 0
      ? (runningKids > 0
          ? t("{n} 个 SubThread，{r} 个运行中", { n: kids.length, r: runningKids })
          : t("{n} 个 SubThread", { n: kids.length }))
      : "";
    const inflightTitle = inflightChip(thread);
    const canDelete = !running;
    const canArchive = !running;
    const confirming = isConfirming("thread", thread.id);
    return (
      <div key={thread.id}>
        <div className={`${shell.treeRow}${thread.id === selectedThreadId ? ` ${shell.active}` : ""}${archived ? ` ${shell.isArchived}` : ""}${confirming ? ` ${shell.isConfirming}` : ""}`}>
          {kids.length > 0 ? (
            <button
              className={`${shell.chev}${isCollapsed ? "" : ` ${shell.open}`}`}
              aria-expanded={!isCollapsed}
              title={isCollapsed ? t("展开") : t("折叠")}
              onClick={() => toggle(thread.id)}
            >
              <Icon name="chevron-right" />
            </button>
          ) : (
            <span className={`${shell.chev} ${shell.hidden}`} />
          )}
          <button
            className={shell.treeNode}
            onClick={() => onSelectThread(thread.id)}
            title={`${thread.title || thread.id}\n${label(thread)} · ${thread.status}${thread.providerId ? `\nprovider: ${thread.providerId}` : ""}${thread.model ? `\nmodel: ${thread.model}` : ""}`}
          >
            {/* 在途黄灯叠在状态图标右上角（不占横向行宽，也不被右侧 .node-actions 盖住） */}
            <span className={shell.statusDotWrap}>
              <span className={`${stream.dot} ${STATUS_DOT[thread.status] ?? ""}`} role="img" aria-label={thread.status}>
                <ThreadIcon status={thread.status} />
              </span>
              {inflightTitle ? (
                <span className={shell.inflightDot} role="img" title={inflightTitle} aria-label={inflightTitle} />
              ) : null}
              {/* 顶层 Thread 未读终态点：完成 accent / 失败 danger，形状/颜色不作唯一信号，title/aria 按成功/失败区分；SubThread 不亮 */}
              {!isSub && thread.unread ? (
                <span
                  className={`${shell.unreadDot}${thread.status === "failed" ? ` ${shell.isFailed}` : ""}`}
                  role="img"
                  title={thread.status === "failed" ? t("未读：失败") : t("未读：已完成")}
                  aria-label={thread.status === "failed" ? t("未读：失败") : t("未读：已完成")}
                />
              ) : null}
            </span>
            <span className={shell.nodeTitle}>{thread.title || thread.id}</span>
            {/* 「等你」徽标两档同色不同义：needsUser=模型挂起等决策（优先），paused=自己停的等恢复。 */}
            {!isSub && thread.needsUser ? (
              <span className={shell.waitingBadge} title={t("等你决策")}>{t("等你")}</span>
            ) : thread.status === "paused" ? (
              <span className={shell.waitingBadge} title={t("已暂停，等你恢复")}>{t("等你")}</span>
            ) : null}
            {parentHint && <span className={shell.childCount}>{t("父：{parentHint}", { parentHint })}</span>}
            {/* 行元信息：SubThread 规模压成「N子·K」（折叠/展开都显示，保证折叠时也看得到子树规模） */}
            {kids.length > 0 && (
              <span className={shell.childCount} title={kidsHint}>
                <span aria-hidden="true">
                  {t("{n}子", { n: kids.length })}
                  {runningKids > 0 && (
                    <span className={shell.childRunning}>
                      {getLocale() === "zh" ? "·" : " · "}
                      {runningKids}
                    </span>
                  )}
                </span>
                <span className={ui.srOnly}>{kidsHint}</span>
              </span>
            )}
            {/* SubThread 工种徽标：1 字符 + 分色，完整工种在 title/aria-label；顶层 Thread 不显示 */}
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
          </button>
          <span className={shell.nodeActions}>
            {canDelete ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${ui.danger}`}
                data-delete-btn
                title={deleteTitle(thread)}
                aria-label={t("删除 Thread {name}", { name: thread.title || thread.id })}
                aria-expanded={confirming}
                onClick={(e) => armThread(thread, e)}
              >
                <Icon name="trash" />
              </button>
            ) : (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={running ? t("运行中，稍后重试") : t("不可删")}
                aria-label={t("删除（运行中不可删）")}
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            {canArchive ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={archived ? t("取消归档") : t("归档")}
                aria-label={archived ? t("取消归档") : t("归档")}
                onClick={() => onArchive(thread.id, !archived)}
              >
                <Icon name="archive" />
              </button>
            ) : (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={t("运行中，稍后重试")}
                aria-label={t("归档（运行中不可归档）")}
                disabled
              >
                <Icon name="archive" />
              </button>
            )}
          </span>
        </div>
        {kids.length > 0 && !isCollapsed && (
          <div className={shell.treeChildren}>{kids.map((k) => renderNode(k, byParent))}</div>
        )}
      </div>
    );
  };

  // Branch 根节点：森林文件树顶层。开合只动本节点，主视图选中不动；
  // 未展开的Branch 无数据（App 懒加载），展开即由 App 拉取；搜索命中时强制展开。
  const renderBranch = (b: Branch): JSX.Element => {
    const isSelected = b.id === selectedBranchId;
    const isOpen = searching || openBranchIds.includes(b.id);
    const list = (searching ? filteredByBranch?.get(b.id) : byBranch.get(b.id)) ?? [];
    const { byParent: branchParents, topLevel: branchTop } = groupKids(list);
    const activeCount = b.activeThreadCount;
    // 已加载 Thread 中有 running 即禁用删除/归档（与 Thread 行同口径）；未加载 Branch以后端判定为准
    // （删跑中 409，归档则允许跑中=中断语义）。
    const runningInBranch = list.some((t) => t.status === "running");
    const canDeleteBranch = !runningInBranch;
    const canArchiveBranch = !runningInBranch;
    const confirmingBranch = isConfirming("branch", b.id);
    return (
      <div key={b.id}>
        <div className={`${shell.treeRow}${isSelected ? ` ${shell.active}` : ""}${confirmingBranch ? ` ${shell.isConfirming}` : ""}`}>
          <button
            className={`${shell.chev}${isOpen ? ` ${shell.open}` : ""}`}
            aria-expanded={isOpen}
            title={isOpen ? t("折叠") : t("展开")}
            onClick={() => onToggleBranch(b.id)}
          >
            <Icon name="chevron-right" />
          </button>
          <button
            className={shell.treeNode}
            onClick={() => onToggleBranch(b.id)}
            title={`${t("Branch：{name}（{n} 个 Thread）", { name: b.title || b.id, n: activeCount })}\n${branchPath(b)}`}
          >
            <span className={shell.branchIcon} aria-hidden="true">
              <GrassBlock />
            </span>
            <span className={`${shell.nodeTitle} font-semibold`}>{b.title || b.id}</span>
            {(() => {
              const c = dashBranchCounts.get(b.id);
              if (!c || (c.running === 0 && c.waiting === 0)) return null;
              return (
                <span className={shell.statusCounts}>
                  {c.running > 0 && (
                    <span className={`${shell.statusCount} text-moss`} title={t("{n} 个 Thread 运行中", { n: c.running })}>
                      <span className={`${shell.statusCountDot} bg-moss`} aria-hidden="true" />
                      {c.running}
                      <span className={ui.srOnly}>{t("{n} 个 Thread 运行中", { n: c.running })}</span>
                    </span>
                  )}
                  {c.waiting > 0 && (
                    <span className={`${shell.statusCount} text-waiting`} title={t("{n} 个等你决策", { n: c.waiting })}>
                      <span className={`${shell.statusCountDot} bg-waiting`} aria-hidden="true" />
                      {c.waiting}
                      <span className={ui.srOnly}>{t("{n} 个等你决策", { n: c.waiting })}</span>
                    </span>
                  )}
                </span>
              );
            })()}
            <span className={shell.childCount}>{t("{n} 个", { n: activeCount })}</span>
          </button>
          <span className={shell.nodeActions}>
            {canDeleteBranch ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${ui.danger}`}
                data-delete-btn
                title={deleteBranchTitle(b)}
                aria-label={t("删除 Branch {name}", { name: b.title || b.id })}
                aria-expanded={confirmingBranch}
                onClick={(e) => armBranch(b, e)}
              >
                <Icon name="trash" />
              </button>
            ) : (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={t("Branch 下有运行中的 Thread，稍后重试")}
                aria-label={t("删除 Branch（运行中不可删）")}
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            {canArchiveBranch ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={t("归档 Branch")}
                aria-label={t("归档 Branch {name}", { name: b.title || b.id })}
                onClick={() => onArchiveBranch(b.id, true)}
              >
                <Icon name="archive" />
              </button>
            ) : (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
                title={t("Branch 下有运行中的 Thread，稍后重试")}
                aria-label={t("归档 Branch（运行中不可归档）")}
                disabled
              >
                <Icon name="archive" />
              </button>
            )}
            <button
              className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
              title={t("在此 Branch 下新建 Thread")}
              aria-label={t("在此 Branch 下新建 Thread")}
              onClick={() => onCreateThread(b.id)}
            >
              <Icon name="plus" />
            </button>
          </span>
        </div>
        {isOpen && (
          <div className={shell.treeChildren}>
            {branchTop.map((t) => renderNode(t, branchParents))}
            {branchTop.length === 0 && (
              <div className={stream.empty}>
                {t("空 Branch，")}
                <button className={shell.link} onClick={() => onCreateThread(b.id)}>
                  {t("新建 Thread")}
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    );
  };

  // 收起轨红点只看已加载的活跃 threads（与搜索同口径）：任一 running 或在途即亮，无数据则不显。
  const hasRunning = threads.some((t) => t.status === "running");
  const hasInflight = threads.some((t) => (t.wakeQueueCount ?? 0) > 0 || (t.runningBgJobs ?? 0) > 0);

  // Super Tree 置顶入口：大像素树形态即状态（running 慢生长、failed 光秃、succeeded 挂果），
  // 状态点分级走 superDotOf（等你紫/未读失败红/未读点/running 呼吸），语义走 title/aria-label。
  const superDot = superThread ? superDotOf(superThread) : null;
  const superDotClass =
    superDot === "waiting"
      ? shell.isWaiting
      : superDot === "failed"
        ? shell.isFailed
        : superDot === "running"
          ? shell.isRunning
          : shell.isUnread;
  const superDotLabel = !superThread || !superDot
    ? ""
    : superDot === "waiting"
      ? superThread.needsUser
        ? t("等你决策")
        : t("已暂停，等你恢复")
      : superDot === "failed"
        ? t("未读：失败")
        : superDot === "unread"
          ? t("未读：已完成")
          : t("运行中");
  const superSelected = !!superThread && superThread.id === selectedThreadId;
  const superTreeState = !superThread
    ? "normal"
    : superThread.status === "failed" || superThread.status === "archived"
      ? "bare"
      : superThread.status === "succeeded"
        ? "fruit"
        : "normal";

  return (
    <aside
      className={shell.sidebar}
      id="app-sidebar"
      ref={sidebarRef}
      role={mobileDrawerOpen ? "dialog" : undefined}
      aria-modal={mobileDrawerOpen ? true : undefined}
      aria-label={mobileDrawerOpen ? t("Thread 列表") : undefined}
      tabIndex={mobileDrawerOpen ? -1 : undefined}
    >
      <div className={shell.sidebarRail}>
        <button
          type="button"
          className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${shell.railAction} ${shell.railLogo}`}
          onClick={onToggleSidebar}
          title={t("展开侧栏")}
          aria-label={t("展开侧栏")}
        >
          <span className={shell.brandMark} aria-hidden="true">
            {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
            <PixelTree kind="oak" scale={1.5} />
          </span>
        </button>
        <button
          type="button"
          className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${shell.railAction}`}
          onClick={() => onCreateThread(selectedBranchId)}
          title={t("在当前 Branch 下新建 Thread")}
          aria-label={t("在当前 Branch 下新建 Thread")}
        >
          <Icon name="plus" />
        </button>
        {/* 收起轨收件箱入口：有未读才有，点开=展开侧栏并直接打开收件箱 popover */}
        {inbox.length > 0 && (
          <span className={shell.statusGearWrap}>
            <button
              type="button"
              className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${shell.railAction}`}
              onClick={() => {
                onInboxOpenChange(true);
                onToggleSidebar();
              }}
              title={inbox.some((item) => item.needsUser) ? t("收件箱（{n} 条待处理）", { n: inbox.length }) : t("收件箱（{n} 条未读）", { n: inbox.length })}
              aria-label={inbox.some((item) => item.needsUser) ? t("收件箱（{n} 条待处理）", { n: inbox.length }) : t("收件箱（{n} 条未读）", { n: inbox.length })}
            >
              <Icon name="inbox" />
            </button>
            <span className={`${shell.railInboxCount}${inbox.some((item) => item.status === "failed" && !item.needsUser) ? ` ${shell.isFailed}` : inbox.some((item) => item.needsUser) ? ` ${shell.isWaiting}` : ""}`} aria-hidden="true">{unreadCountText(inbox.length)}</span>
          </span>
        )}
        <span className={shell.statusGearWrap}>
          <button
            type="button"
            className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${shell.railAction}`}
            onClick={onOpenSettings}
            title={hasUpdate ? t("设置（有新版，去软件更新查看）") : t("供应商配置与默认模型")}
            aria-label={t("设置")}
          >
            <Icon name="gear" strokeWidth={2} />
          </button>
          {updatePercent !== null ? <span className={shell.statusUpdatePct} aria-hidden="true">{updatePercent}%</span> : hasUpdate ? <span className={shell.statusUpdateDot} aria-hidden="true" /> : null}
        </span>
        {hasRunning || hasInflight ? (
          <span
            className={shell.railRunningDot}
            role="img"
            title={hasInflight ? t("有运行中或在途（排队/后台命令）任务") : t("有子任务运行中")}
            aria-label={hasInflight ? t("有运行中或在途任务") : t("有子任务运行中")}
          />
        ) : null}
        {/* 收起轨 Super 入口：沉底（.rail-super-slot margin-top:auto），与展开态底部 dock 同源；
            点选直达不展开侧栏，状态点压右上角 */}
        {superThread && (
          <span className={`${shell.statusGearWrap} ${shell.railSuperSlot}`}>
            <button
              type="button"
              className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn} ${shell.railAction} ${shell.railSuper}${superSelected ? ` ${shell.active}` : ""}`}
              onClick={() => onSelectThread(superThread.id)}
              aria-current={superSelected ? true : undefined}
              title={superDotLabel ? `${t("Super Tree · 总管")}\n${superDotLabel}` : t("Super Tree · 总管")}
              aria-label={superDotLabel ? t("Super Tree（{state}）", { state: superDotLabel }) : "Super Tree"}
            >
              <span className={shell.brandMark} aria-hidden="true">
                <PixelTree
                  kind="oak"
                  scale={2}
                  state={superTreeState}
                  growth={superThread.status === "running"}
                  slowGrowth={superThread.status === "running"}
                />
              </span>
            </button>
            {superDot && (
              <span className={`${shell.superDot} ${shell.superDotRail} ${superDotClass}`} aria-hidden="true" />
            )}
          </span>
        )}
      </div>
      <div className={shell.brandRow}>
        <span className={shell.brandMark} aria-hidden="true">
          {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
          <PixelTree kind="oak" scale={1.5} />
        </span>
        <span className={shell.brandName} title="TreeAgent — tree" aria-label={t("TreeAgent 品牌位")}>tree</span>
        <span className={shell.brandActions}>
          <span className={shell.statusGearWrap}>
            <button
              className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
              onClick={onOpenSettings}
              title={hasUpdate ? t("设置（有新版，去软件更新查看）") : t("供应商配置与默认模型")}
              aria-label={t("设置")}
            >
              <Icon name="gear" strokeWidth={2} />
            </button>
            {updatePercent !== null ? <span className={shell.statusUpdatePct} aria-hidden="true">{updatePercent}%</span> : hasUpdate ? <span className={shell.statusUpdateDot} aria-hidden="true" /> : null}
          </span>
          <button
            className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
            onClick={() => setSearchOpen((v) => !v)}
            title={t("搜索 Branch / Thread（只看已加载）")}
            aria-label={t("搜索 Branch 或 Thread")}
          >
            <Icon name="search" />
          </button>
          <button
            className={`${ui.btn} ${ui.isIcon} ${shell.statusIconBtn}`}
            onClick={onToggleSidebar}
            title={isMobile ? t("关闭 Thread 列表") : t("收起侧栏")}
            aria-label={isMobile ? t("关闭 Thread 列表") : t("收起侧栏")}
          >
            <Icon name="panel-left" />
          </button>
        </span>
      </div>
      {searchOpen && (
        <div className={shell.brandSearch}>
          <input
            className={ui.setInput}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape" && !e.nativeEvent.isComposing) {
                setQuery("");
                setSearchOpen(false);
              }
            }}
            placeholder={t("搜索 Branch / Thread 标题")}
            aria-label={t("搜索 Branch 或 Thread")}
            autoFocus
          />
          <div className={shell.searchScopeHint}>{t("仅搜索已展开的 Branch，展开全部后更全")}</div>
        </div>
      )}
      {/* 顺序按使用频率排：鼠标常停在下方，新建 Thread 高频放下（贴近树区）、新建 Branch 低频退上；主次样式不变。 */}
      <div className={shell.sidebarNew}>
        <button className={shell.newBranchBtn} onClick={onCreateBranch} title={t("新建 Branch")}>
          <Icon name="plus" size={12} /> {t("新建 Branch")}
        </button>
        <button
          className={shell.newDialogBtn}
          onClick={() => onCreateThread(selectedBranchId)}
          title={t("在当前 Branch 下新建 Thread")}
        >
          <Icon name="plus" /> {t("新建 Thread")}
        </button>
      </div>
      {/* 不是 ARIA tree pattern（无 treeitem/键盘导航语义），仅作分组容器，展开态由各 chevron 按钮的 aria-expanded 承担 */}
      <div className={shell.tree} aria-label={t("Branch 文件树")}>
        {/* Branches 汇总行：可整体折叠，运行/等你计数折叠时仍可见；搜索时强制展开。 */}
        <button
          type="button"
          className={shell.branchesHead}
          aria-expanded={searching || !branchesCollapsed}
          title={branchesCollapsed && !searching ? t("展开 Branches") : t("折叠 Branches")}
          onClick={toggleBranchesCollapsed}
        >
          <span className={`${shell.chev}${searching || !branchesCollapsed ? ` ${shell.open}` : ""}`} aria-hidden="true">
            <Icon name="chevron-right" />
          </span>
          <span className={shell.branchesHeadTitle}>Branches</span>
          {(dashRunningTotal > 0 || dashWaitingTotal > 0) && (
            <span className={shell.statusCounts}>
              {dashRunningTotal > 0 && (
                <span className={`${shell.statusCount} text-moss`} title={t("{n} 个 Thread 运行中", { n: dashRunningTotal })}>
                  <span className={`${shell.statusCountDot} bg-moss`} aria-hidden="true" />
                  {dashRunningTotal}
                </span>
              )}
              {dashWaitingTotal > 0 && (
                <span className={`${shell.statusCount} text-waiting`} title={t("{n} 个等你决策", { n: dashWaitingTotal })}>
                  <span className={`${shell.statusCountDot} bg-waiting`} aria-hidden="true" />
                  {dashWaitingTotal}
                </span>
              )}
            </span>
          )}
          <span className={shell.childCount}>{t("{n} 个", { n: branches.length })}</span>
        </button>
        {(searching || !branchesCollapsed) && visibleBranches.map(renderBranch)}
        {(searching || !branchesCollapsed) && visibleBranches.length === 0 && (
          <div className={stream.empty}>
            {searching ? (
              t("无匹配结果，换个关键词试试")
            ) : (
              <>
                {t("暂无 Branch，")}
                <button className={shell.link} onClick={onCreateBranch}>
                  {t("新建 Branch")}
                </button>
              </>
            )}
          </div>
        )}
      </div>
      {/* 固定底部 dock：收件箱 chip 在上、Super Tree 总管入口沉底（左下角锚点）；
          树是侧栏唯一的 flex:1 滚动区，dock 不参与滚动、不挤树的高度 */}
      <div className={shell.sidebarDock}>
        {inbox.length > 0 && (
          <InboxMenu
            branches={branches}
            inbox={inbox}
            open={inboxOpen}
            onOpenChange={onInboxOpenChange}
            onSelectThread={onSelectThread}
            onMarkSeen={onMarkSeen}
            onMarkAll={onMarkAll}
          />
        )}
        {/* Super Tree dash card：总管入口 + 全局状态面板（运行/等你/收件箱/今日汇总）。 */}
        {superThread && (
          <SuperDash
            superThread={superThread}
            dash={dash}
            inboxCount={inbox.length}
            selected={superSelected}
            onSelectThread={onSelectThread}
            onOpenInbox={() => onInboxOpenChange(true)}
          />
        )}
      </div>
      {armedValid && (
        <div
          ref={popoverRef}
          className={shell.deletePopover}
          role="alertdialog"
          aria-label={armedValid.confirmTitle}
          onKeyDown={(e) => {
            if (e.key !== "Tab") return;
            const btns = Array.from(popoverRef.current?.querySelectorAll<HTMLElement>("button") ?? []);
            if (btns.length === 0) return;
            const first = btns[0];
            const last = btns[btns.length - 1];
            const ae = document.activeElement;
            if (e.shiftKey && ae === first) {
              e.preventDefault();
              last.focus();
            } else if (!e.shiftKey && ae === last) {
              e.preventDefault();
              first.focus();
            }
          }}
          style={
            armedValid.above
              ? { top: armedValid.anchorTop - 4, transform: "translateY(-100%)" }
              : { top: armedValid.anchorBottom + 4 }
          }
        >
          <div className={shell.deletePopoverTitle}>{armedValid.confirmTitle}</div>
          <div className={shell.deletePopoverDesc}>{armedValid.confirmDesc}</div>
          <div className={shell.deletePopoverActions}>
            <button type="button" className={`${ui.btn} ${ui.isGhost}`} autoFocus onClick={() => disarm(true)}>
              {t("取消")}
            </button>
            <button
              type="button"
              className={`${ui.btn} ${ui.isDanger} ${ui.armed}`}
              onClick={() => {
                const cur = armedValid;
                disarm();
                if (cur.kind === "thread") onDelete(cur.id);
                else onDeleteBranch(cur.id);
              }}
            >
              {armedValid.kind === "branch" ? t("删除 Branch") : t("删除")}
            </button>
          </div>
        </div>
      )}
      {sidebarOpen && (
        <div
          className={shell.sidebarResizer}
          role="separator"
          aria-orientation="vertical"
          aria-label={t("拖拽调整侧栏宽度，双击恢复默认")}
          aria-valuemin={MIN_SIDEBAR_WIDTH}
          aria-valuemax={MAX_SIDEBAR_WIDTH}
          aria-valuenow={sidebarWidth}
          aria-valuetext={`${sidebarWidth}px`}
          tabIndex={0}
          title={t("拖拽调整宽度（←/→ 每按 10px，Shift 加速），双击恢复默认")}
          onPointerDown={handleResizeDown}
          onPointerMove={handleResizeMove}
          onPointerUp={endResize}
          onPointerCancel={endResize}
          onKeyDown={handleResizeKeyDown}
          onDoubleClick={() => onResizeSidebar(DEFAULT_SIDEBAR_WIDTH)}
        />
      )}
    </aside>
  );
})
