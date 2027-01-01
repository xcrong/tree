import { memo, useEffect, useRef, type JSX } from "react";
import { useDeleteConfirmPopover } from "../hooks/useDeleteConfirmPopover";
import { useIsMobileViewport } from "../hooks/useIsMobileViewport";
import { useResizeHandle } from "../hooks/useResizeHandle";
import { branchPath, useSidebarTree } from "../hooks/useSidebarTree";
import { getLocale, t, useT } from "../i18n";
import type { Branch, Status, Thread, ThreadKind } from "../types";
import { superDotOf } from "../utils/superThread";
import { unreadCountText } from "../utils/unreadCount";
import { GrassBlock } from "./PixelBlock";
import InboxMenu from "./InboxMenu";
import PixelTree from "./PixelTree";
import { ThreadIcon } from "./ThreadIcon";
import { Icon } from "./icons";
import ui from "./ui.module.css";
import shellStyles from "./shell.module.css";
import streamStyles from "./stream.module.css";

export { archivedForcedKey, archivedOpenAfterForcedChange, branchPath } from "../hooks/useSidebarTree";

const STATUS_DOT: Partial<Record<Status, string>> = {
  succeeded: streamStyles.statusSucceeded,
  failed: streamStyles.statusFailed,
  pending: streamStyles.statusPending,
  paused: streamStyles.statusPaused,
  suspended: streamStyles.statusSuspended,
};

interface Props {
  /** Super Tree 总管摘要（置顶入口唯一展示面；普通树/归档/搜索/计数已由 App 过滤掉它）。缺省/空=启动降级无入口。 */
  superThread?: Thread | null;
  /** Branch 列表：森林文件树根节点，点切Branch；选中 Branch展开挂 Thread。 */
  branches: Branch[];
  /** 当前 Branch 下 Thread列表（含 SubThread，用 parentThreadId 区分）。 */
  threads: Thread[];
  /** 全量Thread（未做归档过滤），用于按 parentThreadId 链算级联删除的子孙数；缺省回落到 threads。 */
  allThreads?: Thread[];
  selectedBranchId: string;
  selectedThreadId: string;
  onSelectThread: (id: string) => void;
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
  reviewer: { short: "R", variant: ui.isDanger },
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
  const tree = useSidebarTree({
    branches,
    threads,
    allThreads,
    archivedThreads,
    selectedThreadId,
    openBranchIds,
    onToggleBranch,
    onArchive,
  });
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
    handleArchivedRowArchive,
    byBranch,
    archivedByBranch,
    searchOpen,
    setSearchOpen,
    query,
    setQuery,
    searching,
    filteredByBranch,
    filteredArchivedByBranch,
    visibleBranches,
    effectiveArchivedOpen,
    setArchivedOpen,
    archivedCollapsedBranches,
    setArchivedCollapsedBranches,
  } = tree;
  const { popoverRef, armedValid, isConfirming, armThread, armBranch, disarm, deleteTitle, deleteBranchTitle } = del;

  const renderNode = (thread: Thread, byParent: Map<string, Thread[]>, parentHint?: string, inArchivedPanel?: boolean): JSX.Element => {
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
        <div className={`${shellStyles.treeRow}${thread.id === selectedThreadId ? ` ${shellStyles.active}` : ""}${archived ? ` ${shellStyles.isArchived}` : ""}${confirming ? ` ${shellStyles.isConfirming}` : ""}`}>
          {kids.length > 0 ? (
            <button
              className={`${shellStyles.chev}${isCollapsed ? "" : ` ${shellStyles.open}`}`}
              aria-expanded={!isCollapsed}
              title={isCollapsed ? t("展开") : t("折叠")}
              onClick={() => toggle(thread.id)}
            >
              <Icon name="chevron-right" />
            </button>
          ) : (
            <span className={`${shellStyles.chev} ${shellStyles.hidden}`} />
          )}
          <button
            className={shellStyles.treeNode}
            onClick={() => onSelectThread(thread.id)}
            title={`${thread.title || thread.id}\n${label(thread)} · ${thread.status}${thread.providerId ? `\nprovider: ${thread.providerId}` : ""}${thread.model ? `\nmodel: ${thread.model}` : ""}`}
          >
            {/* 在途黄灯叠在状态图标右上角（不占横向行宽，也不被右侧 .node-actions 盖住） */}
            <span className={shellStyles.statusDotWrap}>
              <span className={`${streamStyles.dot} ${STATUS_DOT[thread.status] ?? ""}`} role="img" aria-label={thread.status}>
                <ThreadIcon status={thread.status} />
              </span>
              {inflightTitle ? (
                <span className={shellStyles.inflightDot} role="img" title={inflightTitle} aria-label={inflightTitle} />
              ) : null}
              {/* 顶层 Thread 未读终态点：完成 accent / 失败 danger，形状/颜色不作唯一信号，title/aria 按成功/失败区分；SubThread 不亮 */}
              {!isSub && thread.unread ? (
                <span
                  className={`${shellStyles.unreadDot}${thread.status === "failed" ? ` ${shellStyles.isFailed}` : ""}`}
                  role="img"
                  title={thread.status === "failed" ? t("未读：失败") : t("未读：已完成")}
                  aria-label={thread.status === "failed" ? t("未读：失败") : t("未读：已完成")}
                />
              ) : null}
            </span>
            <span className={shellStyles.nodeTitle}>{thread.title || thread.id}</span>
            {/* 「等你」徽标两档同色不同义：needsUser=模型挂起等决策（优先），paused=自己停的等恢复。 */}
            {!isSub && thread.needsUser ? (
              <span className={shellStyles.waitingBadge} title={t("等你决策")}>{t("等你")}</span>
            ) : thread.status === "paused" ? (
              <span className={shellStyles.waitingBadge} title={t("已暂停，等你恢复")}>{t("等你")}</span>
            ) : null}
            {parentHint && <span className={shellStyles.childCount}>{t("父：{parentHint}", { parentHint })}</span>}
            {/* 行元信息：SubThread 规模压成「N子·K」（折叠/展开都显示，保证折叠时也看得到子树规模） */}
            {kids.length > 0 && (
              <span className={shellStyles.childCount} title={kidsHint}>
                <span aria-hidden="true">
                  {t("{n}子", { n: kids.length })}
                  {runningKids > 0 && (
                    <span className={shellStyles.childRunning}>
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
          <span className={shellStyles.nodeActions}>
            {canDelete ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${ui.danger}`}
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
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
                title={running ? t("运行中，稍后重试") : t("不可删")}
                aria-label={t("删除（运行中不可删）")}
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            {canArchive ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
                title={archived ? t("取消归档") : t("归档")}
                aria-label={archived ? t("取消归档") : t("归档")}
                onClick={() => (inArchivedPanel ? handleArchivedRowArchive(thread, !archived) : onArchive(thread.id, !archived))}
              >
                <Icon name="archive" />
              </button>
            ) : (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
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
          <div className={shellStyles.treeChildren}>{kids.map((k) => renderNode(k, byParent, undefined, inArchivedPanel))}</div>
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
    // 已加载 Thread 中有 running 即禁用删除（与 Thread 行同口径）；未加载 Branch以后端 409 为准。
    const runningInBranch = list.some((t) => t.status === "running");
    const canDeleteBranch = !runningInBranch;
    const confirmingBranch = isConfirming("branch", b.id);
    return (
      <div key={b.id}>
        <div className={`${shellStyles.treeRow}${isSelected ? ` ${shellStyles.active}` : ""}${confirmingBranch ? ` ${shellStyles.isConfirming}` : ""}`}>
          <button
            className={`${shellStyles.chev}${isOpen ? "" : ` ${shellStyles.open}`}`}
            aria-expanded={isOpen}
            title={isOpen ? t("折叠") : t("展开")}
            onClick={() => onToggleBranch(b.id)}
          >
            <Icon name="chevron-right" />
          </button>
          <button
            className={shellStyles.treeNode}
            onClick={() => onToggleBranch(b.id)}
            title={`${t("Branch：{name}（{n} 个 Thread）", { name: b.title || b.id, n: activeCount })}\n${branchPath(b)}`}
          >
            <span className={shellStyles.branchIcon} aria-hidden="true">
              <GrassBlock />
            </span>
            <span className={shellStyles.nodeTitle}>{b.title || b.id}</span>
            <span className={shellStyles.childCount}>{t("{n} 个", { n: activeCount })}</span>
          </button>
          <span className={shellStyles.nodeActions}>
            {canDeleteBranch ? (
              <button
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${ui.danger}`}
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
                className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
                title={t("Branch 下有运行中的 Thread，稍后重试")}
                aria-label={t("删除 Branch（运行中不可删）")}
                disabled
              >
                <Icon name="trash" />
              </button>
            )}
            <button
              className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
              title={t("在此 Branch 下新建 Thread")}
              aria-label={t("在此 Branch 下新建 Thread")}
              onClick={() => onCreateThread(b.id)}
            >
              <Icon name="plus" />
            </button>
          </span>
        </div>
        {isOpen && (
          <div className={shellStyles.treeChildren}>
            {branchTop.map((t) => renderNode(t, branchParents))}
            {branchTop.length === 0 && !(searching && filteredArchivedByBranch?.has(b.id)) && (
              <div className={streamStyles.empty}>
                {t("空 Branch，")}
                <button className={shellStyles.link} onClick={() => onCreateThread(b.id)}>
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
      ? shellStyles.isWaiting
      : superDot === "failed"
        ? shellStyles.isFailed
        : superDot === "running"
          ? shellStyles.isRunning
          : shellStyles.isUnread;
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
      className={shellStyles.sidebar}
      id="app-sidebar"
      ref={sidebarRef}
      role={mobileDrawerOpen ? "dialog" : undefined}
      aria-modal={mobileDrawerOpen ? true : undefined}
      aria-label={mobileDrawerOpen ? t("Thread 列表") : undefined}
      tabIndex={mobileDrawerOpen ? -1 : undefined}
    >
      <div className={shellStyles.sidebarRail}>
        <button
          type="button"
          className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${shellStyles.railAction} ${shellStyles.railLogo}`}
          onClick={onToggleSidebar}
          title={t("展开侧栏")}
          aria-label={t("展开侧栏")}
        >
          <span className={shellStyles.brandMark} aria-hidden="true">
            {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
            <PixelTree kind="oak" scale={1.5} />
          </span>
        </button>
        {/* 收起轨 Super 入口：与展开态置顶块同源（点选直达，不展开侧栏），状态点压右上角 */}
        {superThread && (
          <span className={shellStyles.statusGearWrap}>
            <button
              type="button"
              className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${shellStyles.railAction} ${shellStyles.railSuper}${superSelected ? ` ${shellStyles.active}` : ""}`}
              onClick={() => onSelectThread(superThread.id)}
              aria-current={superSelected ? true : undefined}
              title={superDotLabel ? `${t("Super Tree · 总管")}\n${superDotLabel}` : t("Super Tree · 总管")}
              aria-label={superDotLabel ? t("Super Tree（{state}）", { state: superDotLabel }) : "Super Tree"}
            >
              <span className={shellStyles.brandMark} aria-hidden="true">
                <PixelTree
                  kind="oak"
                  scale={1.5}
                  state={superTreeState}
                  growth={superThread.status === "running"}
                  slowGrowth={superThread.status === "running"}
                />
              </span>
            </button>
            {superDot && (
              <span className={`${shellStyles.superDot} ${shellStyles.superDotRail} ${superDotClass}`} aria-hidden="true" />
            )}
          </span>
        )}
        <button
          type="button"
          className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${shellStyles.railAction}`}
          onClick={() => onCreateThread(selectedBranchId)}
          title={t("在当前 Branch 下新建 Thread")}
          aria-label={t("在当前 Branch 下新建 Thread")}
        >
          <Icon name="plus" />
        </button>
        {/* 收起轨收件箱入口：有未读才有，点开=展开侧栏并直接打开收件箱 popover */}
        {inbox.length > 0 && (
          <span className={shellStyles.statusGearWrap}>
            <button
              type="button"
              className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${shellStyles.railAction}`}
              onClick={() => {
                onInboxOpenChange(true);
                onToggleSidebar();
              }}
              title={inbox.some((item) => item.needsUser) ? t("收件箱（{n} 条待处理）", { n: inbox.length }) : t("收件箱（{n} 条未读）", { n: inbox.length })}
              aria-label={inbox.some((item) => item.needsUser) ? t("收件箱（{n} 条待处理）", { n: inbox.length }) : t("收件箱（{n} 条未读）", { n: inbox.length })}
            >
              <Icon name="inbox" />
            </button>
            <span className={`${shellStyles.railInboxCount}${inbox.some((item) => item.status === "failed" && !item.needsUser) ? ` ${shellStyles.isFailed}` : inbox.some((item) => item.needsUser) ? ` ${shellStyles.isWaiting}` : ""}`} aria-hidden="true">{unreadCountText(inbox.length)}</span>
          </span>
        )}
        <span className={shellStyles.statusGearWrap}>
          <button
            type="button"
            className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn} ${shellStyles.railAction}`}
            onClick={onOpenSettings}
            title={hasUpdate ? t("设置（有新版，去软件更新查看）") : t("供应商配置与默认模型")}
            aria-label={t("设置")}
          >
            <Icon name="gear" strokeWidth={2} />
          </button>
          {updatePercent !== null ? <span className={shellStyles.statusUpdatePct} aria-hidden="true">{updatePercent}%</span> : hasUpdate ? <span className={shellStyles.statusUpdateDot} aria-hidden="true" /> : null}
        </span>
        {hasRunning || hasInflight ? (
          <span
            className={shellStyles.railRunningDot}
            role="img"
            title={hasInflight ? t("有运行中或在途（排队/后台命令）任务") : t("有子任务运行中")}
            aria-label={hasInflight ? t("有运行中或在途任务") : t("有子任务运行中")}
          />
        ) : null}
      </div>
      <div className={shellStyles.brandRow}>
        <span className={shellStyles.brandMark} aria-hidden="true">
          {/* 品牌位是静态橡树（growth 默认关）；TreeCursor 只属于流式光标 */}
          <PixelTree kind="oak" scale={1.5} />
        </span>
        <span className={shellStyles.brandName} title="TreeAgent — tree" aria-label={t("TreeAgent 品牌位")}>tree</span>
        <span className={shellStyles.brandActions}>
          <span className={shellStyles.statusGearWrap}>
            <button
              className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
              onClick={onOpenSettings}
              title={hasUpdate ? t("设置（有新版，去软件更新查看）") : t("供应商配置与默认模型")}
              aria-label={t("设置")}
            >
              <Icon name="gear" strokeWidth={2} />
            </button>
            {updatePercent !== null ? <span className={shellStyles.statusUpdatePct} aria-hidden="true">{updatePercent}%</span> : hasUpdate ? <span className={shellStyles.statusUpdateDot} aria-hidden="true" /> : null}
          </span>
          <button
            className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
            onClick={() => setSearchOpen((v) => !v)}
            title={t("搜索 Branch / Thread（只看已加载）")}
            aria-label={t("搜索 Branch 或 Thread")}
          >
            <Icon name="search" />
          </button>
          <button
            className={`${ui.btn} ${ui.isIcon} ${shellStyles.statusIconBtn}`}
            onClick={onToggleSidebar}
            title={isMobile ? t("关闭 Thread 列表") : t("收起侧栏")}
            aria-label={isMobile ? t("关闭 Thread 列表") : t("收起侧栏")}
          >
            <Icon name="panel-left" />
          </button>
        </span>
      </div>
      {/* Super Tree 置顶入口：常驻品牌行之下、收件箱之上；选中态复用 .tree-row.active 口径，
          无删除/归档操作（单例总管不进普通树，天然无行操作层）。 */}
      {superThread && (
        <div className={shellStyles.superWrap}>
          <button
            type="button"
            className={`${shellStyles.treeRow} ${shellStyles.superEntry}${superSelected ? ` ${shellStyles.active}` : ""}`}
            onClick={() => onSelectThread(superThread.id)}
            aria-current={superSelected ? true : undefined}
            title={`${superThread.title || "Super Tree"}\n${t("总管 · 调度全部 Branch")}${superDotLabel ? `\n${superDotLabel}` : ""}`}
          >
            <span className={shellStyles.superTree} aria-hidden="true">
              <PixelTree
                kind="oak"
                scale={2}
                state={superTreeState}
                growth={superThread.status === "running"}
                slowGrowth={superThread.status === "running"}
              />
            </span>
            <span className={shellStyles.superText}>
              <span className={shellStyles.superName}>{superThread.title || "Super Tree"}</span>
              <span className={shellStyles.superSub}>{t("总管 · 调度全部 Branch")}</span>
            </span>
            {superDot === "waiting" ? (
              <span className={shellStyles.waitingBadge} title={superDotLabel}>{t("等你")}</span>
            ) : superDot ? (
              <span
                className={`${shellStyles.superDot} ${superDotClass}`}
                role="img"
                title={superDotLabel}
                aria-label={superDotLabel}
              />
            ) : null}
          </button>
        </div>
      )}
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
      {searchOpen && (
        <div className={shellStyles.brandSearch}>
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
          <div className={shellStyles.searchScopeHint}>{t("仅搜索已展开的 Branch，展开全部后更全")}</div>
        </div>
      )}
      {/* 顺序按使用频率排：鼠标常停在下方，新建 Thread 高频放下（贴近树区）、新建 Branch 低频退上；主次样式不变。 */}
      <div className={shellStyles.sidebarNew}>
        <button className={shellStyles.newBranchBtn} onClick={onCreateBranch} title={t("新建 Branch")}>
          <Icon name="plus" size={12} /> {t("新建 Branch")}
        </button>
        <button
          className={shellStyles.newDialogBtn}
          onClick={() => onCreateThread(selectedBranchId)}
          title={t("在当前 Branch 下新建 Thread")}
        >
          <Icon name="plus" /> {t("新建 Thread")}
        </button>
      </div>
      {/* 不是 ARIA tree pattern（无 treeitem/键盘导航语义），仅作分组容器，展开态由各 chevron 按钮的 aria-expanded 承担 */}
      <div className={shellStyles.tree} aria-label={t("Branch 文件树")}>
        {visibleBranches.map(renderBranch)}
        {visibleBranches.length === 0 && (
          <div className={streamStyles.empty}>
            {searching ? (
              t("无匹配结果，换个关键词试试")
            ) : (
              <>
                {t("暂无 Branch，")}
                <button className={shellStyles.link} onClick={onCreateBranch}>
                  {t("新建 Branch")}
                </button>
              </>
            )}
          </div>
        )}
      </div>
      <section className={shellStyles.archivedPanel}>
        <div className={shellStyles.archivedPanelHead}>
          <button
            type="button"
            className={shellStyles.archivedPanelToggle}
            aria-expanded={effectiveArchivedOpen}
            disabled={archivedThreads.length === 0}
            aria-label={t("已归档 Thread 列表")}
            onClick={() => setArchivedOpen(!effectiveArchivedOpen)}
          >
            <span className={`${shellStyles.chev}${effectiveArchivedOpen ? "" : ` ${shellStyles.open}`}`} aria-hidden="true">
              <Icon name="chevron-right" />
            </span>
            <span>{t("已归档 ({n})", { n: archivedThreads.length })}</span>
          </button>
          {/* threads 现恒为活跃份（App partitionArchived 派生），与归档计数同一行展示。 */}
          <span className={shellStyles.sidebarFootCount}>{t("{n} 个 Thread", { n: threads.length })}</span>
        </div>
        {effectiveArchivedOpen && archivedThreads.length > 0 && (
          <div className={shellStyles.archivedPanelBody}>
            {branches.map((b) => {
              const list = (searching ? filteredArchivedByBranch?.get(b.id) : archivedByBranch.get(b.id)) ?? [];
              if (list.length === 0) return null;
              const groupCollapsed = archivedCollapsedBranches.has(b.id);
              const { byParent: archivedParents, topLevel: archivedTop } = groupKids(list);
              const groupIds = new Set(list.map((t) => t.id));
              const parentHintFor = (t: Thread): string | undefined => {
                if (!t.parentThreadId || groupIds.has(t.parentThreadId)) return undefined;
                const parent = (allThreads ?? threads).find((x) => x.id === t.parentThreadId);
                return parent ? parent.title || parent.id : undefined;
              };
              return (
                <div key={b.id}>
                  <button
                    type="button"
                    className={shellStyles.archivedBranchHead}
                    title={branchPath(b)}
                    aria-expanded={!groupCollapsed}
                    onClick={() =>
                      setArchivedCollapsedBranches((prev) => {
                        const next = new Set(prev);
                        if (prev.has(b.id)) next.delete(b.id);
                        else next.add(b.id);
                        return next;
                      })
                    }
                  >
                    <span className={shellStyles.nodeTitle}>{b.title || b.id}</span>
                    <span className={shellStyles.childCount}>{list.length}</span>
                  </button>
                  {!groupCollapsed && (
                    <div className={shellStyles.treeChildren}>
                      {archivedTop.map((t) => renderNode(t, archivedParents, parentHintFor(t), true))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>
      {armedValid && (
        <div
          ref={popoverRef}
          className={shellStyles.deletePopover}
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
          <div className={shellStyles.deletePopoverTitle}>{armedValid.confirmTitle}</div>
          <div className={shellStyles.deletePopoverDesc}>{armedValid.confirmDesc}</div>
          <div className={shellStyles.deletePopoverActions}>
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
          className={shellStyles.sidebarResizer}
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
