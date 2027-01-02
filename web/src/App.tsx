import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import MainTabs from "./components/MainTabs";
import StatusBar from "./components/StatusBar";
import type { BackendState, Branch, DefaultsInfo, ProviderInfo, SetBackend, StatusInfo, StreamEvent, Thread, WorkspacePathInfo, WorkspacePathKind } from "./types";
import { getDefaults, statWorkspacePath, statWorkspacePaths, toErrorMessage } from "./api/client";
import { partitionArchived } from "./api/threads";
import { log } from "./log";
import ToastHost from "./components/Toast";
import { Icon } from "./components/icons";
import { LazyFallback, MobileModelSelect, RightPanelMount, SettingsDialog, TerminalAreas, ThreadMainEmpty, computeSubSummary } from "./components/AppChrome";
import FolderBrowser from "./components/FolderBrowser";
import type { SettingsCloseGuard, SettingsTab } from "./components/Settings";
import { useLiveFeed } from "./hooks/useLiveFeed";
import { useT } from "./i18n";
import { useInflight } from "./hooks/useInflight";
import { useThreadTabActions } from "./hooks/useThreadTabActions";
import { threadIdFromHash, useAppPersistence } from "./hooks/useAppPersistence";
import { useAppStartup } from "./hooks/useAppStartup";
import { useGitContextPolling } from "./hooks/useGitContextPolling";
import { GitBusyContext, useGitBusyGate } from "./hooks/useGitBusyGate";
import { useMirrorRef } from "./hooks/useMirrorRef";
import { deriveModelSelection } from "./utils/modelSelection";
import { modelThinkingOptions, thinkingLabel, useValidEfforts } from "./thinking";
import { showToast } from "./utils/toast";
import { findSuperThread, isSuperThread, withoutSuperThreads } from "./utils/superThread";
import { unreadCountText } from "./utils/unreadCount";
import { useThinkingCycleShortcut } from "./hooks/useThinkingCycleShortcut";
import { EMPTY_LIVE_BUF } from "./hooks/liveBuf";
import { OPEN_BRANCHES_KEY, SEL_THREAD_KEY, readString, readStringList } from "./utils/appStorage";
import { loadTabsByThread, openFiles, resolveThreadTabs, withoutThreadTabs, type ThreadTabs } from "./utils/mainView";
import { useBranchLoader } from "./hooks/useBranchLoader";
import { useAppLayout } from "./hooks/useAppLayout";
import { useAppHashSync } from "./hooks/useAppHashSync";
import { useThreadResidency } from "./hooks/useThreadResidency";
import { useThreadSelection } from "./hooks/useThreadSelection";
import { useBranchMutations } from "./hooks/useBranchMutations";
import { useThreadMutations } from "./hooks/useThreadMutations";
import { useBuildFreshness } from "./hooks/useBuildFreshness";
import { useIsMobileViewport } from "./hooks/useIsMobileViewport";
import { useInbox } from "./hooks/useInbox";
import { useComments } from "./hooks/useComments";
import { useBtw } from "./hooks/useBtw";
import BtwPanel from "./components/BtwPanel";
import { OpenFileContext } from "./components/openFile";
import FilesPane from "./components/FilesPane";
import { ui } from "./components/primitives";
import { shell } from "./components/shellClasses";
import { stream } from "./components/streamClasses";

// Git 视图懒加载拆出首屏包（设置/终端/右面板的懒加载与展示块在 AppChrome）；
// 挂载语义不变——Suspense 只在首次挂载 suspend 时出 fallback。
const GitView = lazy(() => import("./components/GitView"));

export default function App() {
  const t = useT();
  // branches=Branch 列表；threads=已展开多个 Branch的 Thread并集（含 SubThread，用 parentThreadId 区分）。
  const [branches, setBranches] = useState<Branch[]>([]);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [openBranchIds, setOpenBranchIds] = useState<string[]>(() => readStringList(OPEN_BRANCHES_KEY));
  // 各 Thread的 Tab 记忆（列表 + 选中项）：切选中即恢复该 Thread的一套，改 Tab 只写当前 Thread一项。
  const [tabsByThread, setTabsByThread] = useState<Record<string, ThreadTabs>>(() => loadTabsByThread());
  // 选中初值：落地 hash 优先于 localStorage（分享链接直达）；useAppStartup 启动恢复只认
  // localStorage、会在摘要到达后覆写此处初值，故 ready 后须按当前 hash 纠正一次（见下方恢复 effect）。
  const [selectedThreadId, setSelectedThreadId] = useState(
    () => threadIdFromHash(window.location.hash) || readString(SEL_THREAD_KEY),
  );
  // 最新快照镜像：异步回调里同步读，不靠闭包旧值（与 useLiveFeed 的 threadsRef 同口径）。
  // 选中补拉 effect 在下面声明，镜像同步先于它跑，同轮 effect 读到的就是最新快照。
  const threadsRef = useMirrorRef(threads);
  const branchesRef = useMirrorRef(branches);
  const openBranchIdsRef = useMirrorRef(openBranchIds);
  const selectedRef = useMirrorRef(selectedThreadId);
  // 活跃 Branch（未归档）：侧栏活跃树、当前 Branch 回退、空态判定只看它；已归档 Branch 只在归档管理里列。
  const activeBranches = useMemo(() => branches.filter((b) => !b.archived), [branches]);

  const tabs = resolveThreadTabs(tabsByThread, selectedThreadId);
  const rightPanelOpen = tabs.panelOpen;
  const activeTab = tabs.active;
  const activeTerminal = activeTab.startsWith("terminal:") ? activeTab : null;
  const { handleActivateTab, handleOpenDiff, handleOpenFiles, handleAddTerminal, handleCloseTab } = useThreadTabActions(
    selectedThreadId,
    setTabsByThread,
  );
  // 「文件」分栏当前预览文件与目标行（按 Thread 记在内存 state，业务判定不落 localStorage）；
  // 同路径换 line 也写新对象以重触发滚动；line 为 undefined 清掉旧行。
  const [filesView, setFilesView] = useState<Record<string, { path: string; line?: number; endLine?: number }>>({});
  // 路径 chip 指向目录时的工作区浏览落点（按 Thread 记，seq 变化驱动左树重挂到新目录；预览不变）。
  const [filesNav, setFilesNav] = useState<Record<string, { path: string; seq: number }>>({});
  // 路径 chip 存在性缓存（按 Thread 记在内存）：确认 missing/denied 的 chip 退化成普通 code（不再高亮可点）。
  // 渲染侧 PathChip 经 ensurePathKind 声明用到的路径，未确认的汇聚成批（60ms 合并、按 64 条分块）
  // 一次 POST /paths 探完，不逐 chip 打请求。
  const [pathKinds, setPathKinds] = useState<Record<string, Record<string, WorkspacePathKind>>>({});
  const pathKindsRef = useRef(pathKinds);
  useEffect(() => {
    pathKindsRef.current = pathKinds;
  }, [pathKinds]);
  const pendingPathsRef = useRef<Map<string, Set<string>>>(new Map());
  const pathFlushRef = useRef<number | null>(null);
  const rememberPathKinds = useCallback((tid: string, items: WorkspacePathInfo[]) => {
    if (items.length === 0) return;
    setPathKinds((prev) => {
      const next = { ...prev[tid] };
      let changed = false;
      for (const it of items) {
        if (next[it.path] !== it.kind) {
          next[it.path] = it.kind;
          changed = true;
        }
      }
      return changed ? { ...prev, [tid]: next } : prev;
    });
  }, []);
  const ensurePathKind = useCallback((path: string) => {
    const tid = selectedThreadId;
    if (!tid || !path || pathKindsRef.current[tid]?.[path] !== undefined) return;
    let set = pendingPathsRef.current.get(tid);
    if (set === undefined) {
      set = new Set<string>();
      pendingPathsRef.current.set(tid, set);
    }
    if (set.has(path)) return;
    set.add(path);
    if (pathFlushRef.current !== null) return;
    pathFlushRef.current = window.setTimeout(() => {
      pathFlushRef.current = null;
      const queued = pendingPathsRef.current;
      pendingPathsRef.current = new Map();
      for (const [t, paths] of queued) {
        const list = [...paths].filter((p) => pathKindsRef.current[t]?.[p] === undefined);
        for (let i = 0; i < list.length; i += 64) {
          const chunk = list.slice(i, i + 64);
          void statWorkspacePaths(t, chunk)
            .then((r) => rememberPathKinds(t, r.items))
            .catch((e) => log.warn("app.stat_workspace_paths_failed", "批量判断工作区路径失败", e));
        }
      }
    }, 60);
  }, [selectedThreadId, rememberPathKinds]);
  useEffect(
    () => () => {
      if (pathFlushRef.current !== null) window.clearTimeout(pathFlushRef.current);
    },
    [],
  );
  // 打开路径：先向后端问它是文件/目录/不存在/不允许，再决定在「文件」分栏预览文件、定位目录，还是提示。
  const openFile = useCallback((path: string, line?: number, endLine?: number) => {
    if (!selectedThreadId || !path) return;
    const tid = selectedThreadId;
    void statWorkspacePath(tid, path)
      .then((info) => {
        rememberPathKinds(tid, info.path === path ? [info] : [info, { path, kind: info.kind }]);
        if (info.kind === "missing") {
          showToast(t("找不到文件或目录：{path}", { path }), "error");
          return;
        }
        if (info.kind === "denied") {
          showToast(t("只能打开用户家目录或临时目录内的路径：{path}", { path }), "error");
          return;
        }
        if (info.kind === "dir") {
          setFilesNav((prev) => ({ ...prev, [tid]: { path: info.path, seq: (prev[tid]?.seq ?? 0) + 1 } }));
          setTabsByThread((prev) => openFiles(prev, tid));
          return;
        }
        setFilesView((prev) => ({ ...prev, [tid]: { path: info.path || path, line, endLine } }));
        setTabsByThread((prev) => openFiles(prev, tid));
      })
      .catch((e) => {
        log.warn("app.open_workspace_path_failed", "打开工作区路径失败", e);
        showToast(t("无法打开 {path}：{msg}", { path, msg: toErrorMessage(e) }), "error");
      });
  }, [selectedThreadId, t, rememberPathKinds]);
  const pathKind = useCallback(
    (path: string) => (selectedThreadId ? pathKinds[selectedThreadId]?.[path] : undefined),
    [selectedThreadId, pathKinds],
  );
  const filesNavNow = selectedThreadId ? filesNav[selectedThreadId] : undefined;
  const filesViewNow = selectedThreadId ? filesView[selectedThreadId] : undefined;
  const openFileCtx = useMemo(
    () => (selectedThreadId ? { openFile, pathKind, ensurePathKind } : null),
    [selectedThreadId, openFile, pathKind, ensurePathKind],
  );
  const residency = useThreadResidency(selectedRef);
  const layout = useAppLayout({
    selectedThreadId,
    tabsByThread,
    rightPanelOpen,
    activeTab,
    branchesCount: activeBranches.length,
    threads,
    setTabsByThread,
  });
  const isMobileViewport = useIsMobileViewport();
  // 移动抽屉打开时主区/底栏 inert，焦点只能在抽屉内；关闭时 effect cleanup 自动还原。
  useEffect(() => {
    if (!isMobileViewport || !layout.sidebarOpen) return;
    const els = [document.querySelector(".main"), document.querySelector(".statusbar")].filter(Boolean) as Element[];
    for (const el of els) el.setAttribute("inert", "");
    return () => {
      for (const el of els) el.removeAttribute("inert");
    };
  }, [isMobileViewport, layout.sidebarOpen]);
  const { loadedRef, bumpBranchLoadGen, refreshBranches, adoptCreatedBranch, ensureBranchLoaded, handleSidebarToggleBranch } = useBranchLoader({
    openBranchIds,
    setBranches,
    setOpenBranchIds,
    setThreads,
    branchesRef,
    openBranchIdsRef,
  });

  // 事件订阅起点（启动快照的 X-Event-Cursor）：undefined=启动快照还没回来，此时不建 SSE。
  // 只在启动链里写一次，之后不变（自动重连靠浏览器回带 Last-Event-ID）。
  const [eventCursor, setEventCursor] = useState<string | undefined>(undefined);
  const [online, setOnline] = useState(false);
  const [sending, setSending] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [defaults, setDefaults] = useState<DefaultsInfo | null>(null);
  // 底栏后端状态与文案成对：state 决定灯色/空闲态（调用方显式给），text 只展示；
  // 不再从文案正则反推状态（文案走 i18n 后必改，反推必错）。provider/model/effort 仍由下方直派生。
  const [backend, setBackendState] = useState<{ state: BackendState; text: string }>(() => ({
    state: "connecting",
    text: t("连接中…"),
  }));
  // 稳定写入口（同 useState setter 引用恒稳，下游 effect deps 不会抖动）；状态必须调用方显式给。
  const setBackend = useCallback<SetBackend>((state, text) => {
    setBackendState({ state, text });
  }, []);
  const [settingsOpen, setSettingsOpen] = useState(false);
  // 打开设置时定位的初始 Tab（契约：Settings 的 initialTab）；undefined 走 Settings 默认页。
  const [settingsInitialTab, setSettingsInitialTab] = useState<SettingsTab | undefined>(undefined);
  // Settings 脏确认守卫注册点：Settings 挂载时注册 {requestClose}、卸载清 null，遮罩点击经此拦截。
  const settingsCloseGuardRef = useRef<SettingsCloseGuard | null>(null);
  // Settings 关闭单点：遮罩放行（无脏）与 Settings 自关（确认放弃）共用，关后补拉默认配置。
  const handleSettingsClose = useCallback(() => {
    setSettingsOpen(false);
    getDefaults().then((d) => setDefaults(d)).catch((e) => log.warn("app.defaults_refetch_failed", "关闭设置后补拉默认配置失败", e));
  }, []);
  // 底栏停止按钮飞行态：防重入，SSE thread.interrupted 回来后 useLiveFeed 置终态/停态。
  const [stopping, setStopping] = useState(false);
  // 暂停是协作式请求：成功后按 threadId 保住「已请求、状态暂时仍是 running」窗口的「暂停中…」与禁重入；
  // 状态一旦离开 running（paused/suspended/终态）或切到别的 Thread，pausing 自动失效。
  const [pauseRequestedId, setPauseRequestedId] = useState<string | null>(null);
  const [resumePendingId, setResumePendingId] = useState<string | null>(null);
  // 软件更新小红点：启动空闲调一次 fetchVersion（失败静默不打扰），
  // 有更新时在设置齿轮上打点；进设置页再按需 force 刷新（见 UpdateSection）。
  const [hasUpdate, setHasUpdate] = useState(false);
  // 更新下载百分比（SSE update.progress 广播）：侧栏齿轮旁同步显示，终态清掉。
  const [updatePercent, setUpdatePercent] = useState<number | null>(null);
  useEffect(() => {
    const onProgress = (e: Event) => {
      const pr = (e as CustomEvent<{ phase: string; percent: number; total: number }>).detail;
      setUpdatePercent(pr && pr.phase === "downloading" && pr.total > 0 ? pr.percent : null);
    };
    window.addEventListener("tree:update-progress", onProgress);
    return () => window.removeEventListener("tree:update-progress", onProgress);
  }, []);
  // hash 同步的跨 hook 协调 ref：ready 镜像由 useAppStartup 之后的 effect 写（本 hook 的
  // effect 在同 commit 先跑，ready 当帧仍按启动中口径）；apply 标记由 hash 读侧置位、
  // useAppPersistence 写侧消费。hashRestoredRef 保证落地 hash 只在 ready 后纠正一次。
  const startupReadyRef = useRef(false);
  const hashApplyRef = useRef(false);
  const hashRestoredRef = useRef(false);
  useAppPersistence({
    openBranchIds,
    sidebarOpen: layout.sidebarOpen,
    sidebarWidth: layout.sidebarWidth,
    rightPanelWidth: layout.rightPanelWidth,
    tabsByThread,
    selectedThreadId,
    setSelectedThreadId,
    startupReadyRef,
    hashApplyRef,
  });

  // 删 Thread 清 tabs 单点：本地删除与 SSE 删除（useLiveFeed onThreadGone）共用，只摘 drop 集，
  // 不按 threads 列表剪枝（那会误删未加载/存档 Thread 的记忆）。
  const removeThreadTabs = useCallback((drop: Set<string>) => {
    setTabsByThread((prev) => withoutThreadTabs(prev, drop));
  }, []);

  // 收件箱（后端 meta.json 唯一真相）：本地已读回调只即时熄红点，不持久化判定。
  const handleLocalSeen = useCallback((id: string) => {
    setThreads((prev) => prev.map((x) => (x.id === id ? { ...x, unread: false } : x)));
  }, []);
  const handleLocalSeenAll = useCallback((ids: ReadonlySet<string>) => {
    setThreads((prev) => prev.map((x) => (ids.has(x.id) ? { ...x, unread: false } : x)));
  }, []);
  const inbox = useInbox({
    online,
    selectedThreadId,
    onLocalSeen: handleLocalSeen,
    onLocalSeenAll: handleLocalSeenAll,
  });
  const inboxRef = useMirrorRef(inbox.inbox);
  // 收件箱 popover 开合（单一来源）：侧栏 chip、收起轨入口、移动端顶栏入口都能打开同一份。
  const [inboxOpen, setInboxOpen] = useState(false);
  // 侧栏收起即收起 popover（收起轨 / 移动端抽屉重开不残留上次开合态）：在开关入口收口，
  // 不靠 effect 补 setState（react(set-state-in-effect) 拦，且对「同批渲染里先开再展开」不敏感）。
  const sidebarOpen = layout.sidebarOpen;
  const toggleSidebar = layout.handleSidebarToggle;
  const handleSidebarToggle = useCallback(() => {
    if (sidebarOpen) setInboxOpen(false);
    toggleSidebar();
  }, [sidebarOpen, toggleSidebar]);

  // 边注评论 SSE 桥：useLiveFeed 先用 ref 占位，useComments 声明后把 applyEvent 接进来，
  // 避免构造期循环依赖，也不让内联回调变化重建 SSE 连接。
  const commentEventSinkRef = useRef<(ev: StreamEvent) => void>(() => {});
  const commentRefreshRef = useRef<() => void>(() => {});
  // /btw 侧问 SSE 桥（与评论同口径）：同一连接接 btw_delta / btw_record，不新建 EventSource。
  const btwEventSinkRef = useRef<(ev: StreamEvent) => void>(() => {});
  const btwRefreshRef = useRef<() => void>(() => {});
  // 流式增量 + SSE 订阅收敛到 useLiveFeed（rAF 节流聚合 delta，rev 守卫落地快照，seq 游标续传）。
  // branch.deleted 跨端同步由 useLiveFeed 摘 Branch + 摘其下 Thread（各 Thread thread.deleted 先行）。
  // loadedRef 交给它：收到 resync 帧/检测到 seq 缺号后按「已展开 Branch」重拉可见快照（resyncOnce）。
  // sinceCursor 为启动快照游标：未就绪时 hook 不订阅，保证「先取快照再订阅」。
  const { liveMap, setLiveMap } = useLiveFeed({
    online,
    sinceCursor: eventCursor,
    branches,
    threads,
    setThreads,
    setSelectedThreadId,
    setBackend,
    setBranches,
    setOpenBranchIds,
    loadedRef,
    onThreadGone: removeThreadTabs,
    residentKeep: residency.residentKeepIds,
    onInboxDirty: inbox.scheduleRefresh,
    onCommentEvent: (ev) => commentEventSinkRef.current(ev),
    onBtwEvent: (ev) => btwEventSinkRef.current(ev),
    onResync: () => {
      commentRefreshRef.current();
      btwRefreshRef.current();
    },
  });
  const comments = useComments(selectedThreadId);
  const btw = useBtw(selectedThreadId);
  // 底栏「旁路提问」入口：展开/收起面板（= 裸 /btw 的等效入口；收起不取消在跑的一轮）。
  const btwIsOpen = btw.open;
  const btwClosePanel = btw.closePanel;
  const btwOpenHistory = btw.openHistory;
  const handleToggleBtw = useCallback(() => {
    if (btwIsOpen) btwClosePanel();
    else btwOpenHistory();
  }, [btwIsOpen, btwClosePanel, btwOpenHistory]);
  useEffect(() => {
    commentEventSinkRef.current = comments.applyEvent;
    commentRefreshRef.current = comments.refresh;
    btwEventSinkRef.current = btw.applyEvent;
    btwRefreshRef.current = btw.refresh;
  }, [comments.applyEvent, comments.refresh, btw.applyEvent, btw.refresh]);

  const selection = useThreadSelection({
    selectedThreadId,
    setSelectedThreadId,
    setSidebarOpen: layout.setSidebarOpen,
    setThreads,
    setLiveMap,
    threads,
    threadsRef,
    selectedRef,
    touchRecent: residency.touchRecent,
    residentKeepIds: residency.residentKeepIds,
  });

  // 收件箱条目跳转：若目标 Thread 所在 Branch 未展开/未载入，先补拉摘要再切选中，
  // 避免选中态在并集到达前被 hash 失效兜底清掉。
  const selectThread = selection.handleSelectThread;
  const handleInboxSelect = useCallback((id: string, branchIdHint?: string) => {
    // dash card 行自带 branchId（目标 Branch 可能未展开/未载入，inbox/threads 并集里查不到）：
    // 优先用提示定位 Branch 先补拉，否则直接选中会被 hash 失效兜底清成空态。
    const bid = branchIdHint
      ?? inboxRef.current.find((x) => x.id === id)?.branchId
      ?? threadsRef.current.find((x) => x.id === id)?.branchId;
    if (bid && !loadedRef.current.has(bid)) {
      // 拉/落地失败就不选中：否则目标不在并集，会被 hash 失效兜底清成空态且无提示。
      void ensureBranchLoaded(bid).then((ok) => {
        if (ok) selectThread(id);
        else showToast(t("打开失败，请重试"), "error");
      });
      return;
    }
    selectThread(id);
  }, [inboxRef, threadsRef, loadedRef, ensureBranchLoaded, selectThread, t]);

  // 写操作闸门提到 App 层：底栏推拉与 GitView 各页写操作共用同一把（Provider 下发），防并发撞 409。
  const gitGate = useGitBusyGate();
  const { gitStatus, ctxInfo, gitBusy, gitAction, handleGitAction } = useGitContextPolling({
    online,
    selectedThreadId,
    gate: gitGate,
    // 无 workspace 的 Thread（Super Tree）不轮询 git，底栏不显示假路径/git 段；容量树照常。
    gitEnabled: (threads.find((t) => t.id === selectedThreadId)?.workspaces.length ?? 0) > 0,
  });

  const { startupState, retryStartup } = useAppStartup({
    setOnline,
    setProviders,
    setDefaults,
    setBackend,
    setBranches,
    setOpenBranchIds,
    setThreads,
    setSelectedThreadId,
    setHasUpdate,
    loadedRef,
    setEventCursor,
  });
  useAppHashSync({
    startupState,
    startupReadyRef,
    hashApplyRef,
    hashRestoredRef,
    threads,
    threadsRef,
    selectedThreadId,
    selectedRef,
    setSelectedThreadId,
  });

  // Super Tree 与普通 Thread 同住并集，但普通面（树/归档/搜索/计数）一律过滤掉它，只在置顶入口出现。
  const superThread = useMemo(() => findSuperThread(threads), [threads]);
  const { active: activeThreads, archived: archivedThreads } = useMemo(
    () => partitionArchived(withoutSuperThreads(threads)),
    [threads],
  );

  const selected = useMemo(
    () => threads.find((t) => t.id === selectedThreadId),
    [threads, selectedThreadId],
  );
  const isSuperSelected = isSuperThread(selected);
  // 当前 Branch：选中 Thread所在 Branch 优先，回退首个展开 Branch，再回退首个活跃 Branch；无活跃 Branch即 undefined。
  // 选中 Super（branchId=""）时不指向它，「新建 Thread」目标落回展开/首个活跃 Branch；已归档 Branch 不参与回退。
  const activeBranch = useMemo(
    () =>
      (selected && !isSuperThread(selected) ? activeBranches.find((b) => b.id === selected.branchId) : undefined) ??
      activeBranches.find((b) => b.id === openBranchIds[0]) ??
      activeBranches[0],
    [activeBranches, openBranchIds, selected],
  );
  const childrenThreads = useMemo(
    () =>
      threads
        .filter((t) => t.parentThreadId === selectedThreadId && t.status !== "archived")
        .slice()
        .reverse(),
    [threads, selectedThreadId],
  );
  // SubThread 的父 Thread（同 Branch 摘要必在并集内；缺失=孤儿/未加载，快捷入口不渲染死链）。
  const parentThread = useMemo(
    () =>
      selected?.parentThreadId
        ? threads.find((t) => t.id === selected.parentThreadId)
        : undefined,
    [threads, selected],
  );
  // 选中 Thread 的直属子任务汇总（计算在 AppChrome.computeSubSummary，BlockStream 只在合计>0 时渲染）。
  const subSummary = useMemo(() => computeSubSummary(threads, selectedThreadId), [threads, selectedThreadId]);
  const inflight = useInflight(selected);

  const isSubSelected = !!selected?.parentThreadId;
  // 底栏选择直派生（规则见 deriveModelSelection，无派生 effect、无乐观双写）。
  const derivedSelection = useMemo(
    () => deriveModelSelection(selected, providers, defaults, threads),
    [selected, providers, defaults, threads],
  );
  const status: StatusInfo = useMemo(
    () => ({ ...derivedSelection, backendState: backend.state, backend: backend.text }),
    [derivedSelection, backend],
  );

  const branchMutations = useBranchMutations({
    online,
    branches: activeBranches,
    activeBranch,
    loadedRef,
    adoptCreatedBranch,
    bumpBranchLoadGen,
    removeThreadTabs,
    recentRef: residency.recentRef,
    branchesRef,
    threadsRef,
    openBranchIds,
    refreshBranches,
    setBackend,
    setBranches,
    setThreads,
    setOpenBranchIds,
    setSelectedThreadId,
    setTabsByThread,
    setPendingFocusThreadId: layout.setPendingFocusThreadId,
    setSidebarOpen: layout.setSidebarOpen,
    touchRecent: residency.touchRecent,
    residentKeepIds: residency.residentKeepIds,
  });
  const pausing = pauseRequestedId !== null && pauseRequestedId === selectedThreadId && selected?.status === "running";
  const resuming = resumePendingId !== null && resumePendingId === selectedThreadId;
  const threadMutations = useThreadMutations({
    online,
    selected,
    selectedThreadId,
    selectedRef,
    status,
    derivedSelection,
    activeBranch,
    sending,
    stopping,
    pauseRequestedId,
    resumePendingId,
    setPauseRequestedId,
    setResumePendingId,
    openBranchIds,
    recentRef: residency.recentRef,
    branchesRef,
    threadsRef,
    setBackend,
    setSending,
    setStopping,
    setProviders,
    setThreads,
    setTabsByThread,
    setSelectedThreadId,
    setLiveMap,
    removeThreadTabs,
    refreshBranches,
    residentKeepIds: residency.residentKeepIds,
    handleCreate: branchMutations.handleCreate,
    askBtw: btw.ask,
    openBtwHistory: btw.openHistory,
  });
  // 设置页归档管理取消归档：走侧栏同一条归档链路（false=恢复），保持单一入口。
  const unarchiveThread = threadMutations.handleSidebarArchive;
  const handleSettingsUnarchive = useCallback(
    (id: string) => unarchiveThread(id, false),
    [unarchiveThread],
  );
  // 设置页归档管理取消归档 Branch：只恢复 Branch 自身（threads 保持归档），与侧栏归档同一条链路。
  const unarchiveBranch = branchMutations.handleArchiveBranch;
  const handleSettingsUnarchiveBranch = useCallback(
    (id: string) => unarchiveBranch(id, false),
    [unarchiveBranch],
  );
  // 侧栏齿轮入口：选中 SubThread 时底栏两下拉全灰，直落「默认模型」页才够得着唯一能改它的地方。
  const handleStatusBarOpenSettings = useCallback(() => {
    setSettingsInitialTab(isSubSelected ? "subthreads" : undefined);
    setSettingsOpen(true);
  }, [isSubSelected]);

  // Shift+Tab 切思考强度（与 pi 同键位）：档位表与底栏下拉同口径（模型档案优先，缺失回落后端下发表）。
  // 只在可改时接管（子线程/离线/无供应商放行给浏览器），切完落底栏提示并走底栏同一条写入路径。
  const validLevels = useValidEfforts();
  const thinkingOptions = useMemo(
    () => modelThinkingOptions(providers, status.provider, status.model ?? "", validLevels),
    [providers, status.provider, status.model, validLevels],
  );
  const handleCycleThinkingStatusChange = threadMutations.handleStatusBarChange;
  const handleCycleThinking = useCallback(
    (nextEffort: string) => {
      const label = nextEffort === "off" || nextEffort === "none" ? thinkingLabel(nextEffort) : nextEffort;
      showToast(t("思考强度：{level}", { level: label }), "info");
      handleCycleThinkingStatusChange({ ...status, thinkingEffort: nextEffort });
    },
    [status, t, handleCycleThinkingStatusChange],
  );
  useThinkingCycleShortcut({
    options: thinkingOptions,
    effort: status.thinkingEffort ?? "",
    disabled: isSubSelected || !online || providers.length === 0,
    onCycle: handleCycleThinking,
  });

  const live = selectedThreadId ? (liveMap[selectedThreadId] ?? EMPTY_LIVE_BUF) : EMPTY_LIVE_BUF;
  // 主视图分支：默认只 Thread；没有动态 Tab 时不渲染改动/终端任何内容区。
  // Super Tree 无 Branch/workspace：没有改动/文件，但可用终端（Tab 与右侧面板）；终端 Tab 激活时让出主区。
  const showDiff = !isSuperSelected && activeTab === "diff" && activeBranches.length > 0;
  const showThread = activeTab === "thread" || (isSuperSelected && activeTerminal === null);
  const showRightPanel = layout.showRightPanel;
  const buildStale = useBuildFreshness();

  return (
    <div
      className={`${layout.sidebarOpen ? shell.app : `${shell.app} ${shell.collapsed}`}${showRightPanel ? ` ${shell.panelOpen}` : ""}`}
      style={
        {
          "--tree-sidebar-width": `${layout.sidebarWidth}px`,
          "--tree-panel-width": `${layout.rightPanelWidth}px`,
        } as CSSProperties
      }
    >
      {buildStale && (
        <div className={shell.buildStaleBanner} role="status">
          <span>{t("界面已更新，当前页面为旧版本")}</span>
          <button type="button" className={ui.btnGhost} onClick={() => window.location.reload()}>{t("重新加载")}</button>
        </div>
      )}
      <Sidebar
        superThread={superThread ?? null}
        branches={activeBranches}
        threads={activeThreads}
        allThreads={threads}
        selectedBranchId={activeBranch?.id ?? ""}
        selectedThreadId={selectedThreadId}
        openBranchIds={openBranchIds}
        onToggleBranch={handleSidebarToggleBranch}
        sidebarOpen={sidebarOpen}
        onToggleSidebar={handleSidebarToggle}
        onOpenSettings={handleStatusBarOpenSettings}
        hasUpdate={hasUpdate}
        updatePercent={updatePercent}
        sidebarWidth={layout.sidebarWidth}
        onResizeSidebar={layout.handleSidebarResize}
        onCreateThread={branchMutations.handleSidebarCreateThread}
        onCreateBranch={branchMutations.handleSidebarCreateBranch}
        onDelete={threadMutations.handleSidebarDelete}
        onDeleteBranch={branchMutations.handleSidebarDeleteBranch}
        onArchiveBranch={branchMutations.handleSidebarArchiveBranch}
        onArchive={threadMutations.handleSidebarArchive}
        archivedThreads={archivedThreads}
        inbox={inbox.inbox}
        inboxOpen={inboxOpen}
        onInboxOpenChange={setInboxOpen}
        onSelectThread={handleInboxSelect}
        onMarkSeen={(id) => void inbox.markSeen(id)}
        onMarkAll={() => void inbox.markAll()}
      />
      {layout.sidebarOpen && (
        <button
          type="button"
          className={shell.sidebarScrim}
          aria-hidden="true"
          tabIndex={-1}
          onClick={handleSidebarToggle}
        />
      )}
      <main className={shell.main}>
        <div className={shell.mobileTopbar}>
          <button
            type="button"
            className={shell.mobileNavBtn}
            aria-expanded={sidebarOpen}
            aria-controls="app-sidebar"
            aria-label={sidebarOpen ? t("关闭 Thread 列表") : t("打开 Thread 列表")}
            onClick={handleSidebarToggle}
          >
            <Icon name="panel-left" /> Thread
          </button>
          <span className={shell.mobileTopbarTitle}>{selected?.title || "tree"}</span>
          {/* 移动端抽屉关闭时唯一的未读可见面：点开=展开抽屉并打开收件箱 popover */}
          {inbox.inbox.length > 0 && (
            <button
              type="button"
              className={shell.mobileInboxBtn}
              onClick={() => {
                if (!sidebarOpen) handleSidebarToggle();
                setInboxOpen(true);
              }}
              title={t("收件箱（{n} 条未读）", { n: inbox.inbox.length })}
              aria-label={t("收件箱（{n} 条未读）", { n: inbox.inbox.length })}
            >
              <Icon name="inbox" />
              <span>{unreadCountText(inbox.inbox.length)}</span>
            </button>
          )}
          {/* ≤720px 底栏 .status-right 整段隐藏，顶栏补紧凑模型下拉（组件在 AppChrome） */}
          <MobileModelSelect providers={providers} status={status} isSubSelected={isSubSelected} onStatusChange={threadMutations.handleStatusBarChange} />
        </div>
        {(activeBranches.length > 0 || isSuperSelected) && (
          <MainTabs
            tabs={tabs}
            git={gitStatus}
            onActivate={handleActivateTab}
            onClose={handleCloseTab}
            onAddTerminal={handleAddTerminal}
            onOpenFiles={handleOpenFiles}
            canAddTerminal={selectedThreadId !== ""}
            threadOnly={isSuperSelected}
            rightPanelOpen={rightPanelOpen}
            onToggleRightPanel={layout.handleToggleRightPanel}
            canToggleRightPanel={selectedThreadId !== ""}
          />
        )}
        {online && providers.length === 0 && (activeBranches.length > 0 || isSuperSelected) && (
          <div className={shell.providerGuide} role="status">
            <span className={shell.providerGuideText}>{t("还没有配模型，配好供应商才能发消息")}</span>
            <button type="button" className={ui.btnPrimary} onClick={handleStatusBarOpenSettings}>
              {t("去设置")}
            </button>
          </div>
        )}
        <OpenFileContext.Provider value={openFileCtx}>
        {/* 按 threadId 为键整块重挂：切换时走 thread-enter 淡入（见 styles.css），遮终端 snapshot 回放延迟的闪动 */}
        <div className={shell.threadSwitch} key={selectedThreadId || "none"}>
        {/* Git 视图自己占满主视图剩余高度（双栏 + 底栏），不再套 .scroll 滚动容器 */}
        {showDiff &&
          (selectedThreadId ? (
            <Suspense fallback={<LazyFallback />}>
              {/* 闸门 Provider 只罩 GitView 子树：各子页 useGitOp 与推拉按钮共用 App 层同一把 gate。 */}
              <GitBusyContext.Provider value={gitGate}>
                <GitView key={selectedThreadId} threadId={selectedThreadId} git={gitStatus} workdir={selected?.workspaces?.[0]?.Path ?? ""} gitBusy={gitBusy} gitAction={gitAction} onGitAction={handleGitAction} />
              </GitBusyContext.Provider>
            </Suspense>
          ) : (
            <div className={stream.scroll}>
              <div className={stream.streamEmpty}>{t("先选一个 Thread，再看它的 Git 改动")}</div>
            </div>
          ))}
        {showThread && (
          <div className={`${stream.scroll}${selected?.status === "running" ? ` ${stream.streaming}` : ""}${isSuperSelected ? ` ${stream.scrollSuper}` : ""}`} ref={layout.scrollRef}>
            {startupState === "loading" || startupState === "failed" || (activeBranches.length === 0 && !isSuperSelected) ? (
              <ThreadMainEmpty
                kind={startupState === "loading" ? "loading" : startupState === "failed" ? "failed" : "empty"}
                onCreateBranch={branchMutations.handleSidebarCreateBranch}
                onRetry={retryStartup}
                hasProvider={providers.length > 0}
                onOpenSettings={handleStatusBarOpenSettings}
              />
            ) : (
              <BlockStream
                thread={selected}
                parentThread={parentThread}
                subSummary={subSummary}
                childSubThreads={childrenThreads}
                switching={selection.switchingThreadId !== "" && selection.switchingThreadId === selectedThreadId}
                onOpenThread={selection.handleSelectThread}
                onSend={threadMutations.handleSend}
                sending={sending}
                live={live}
                autoFocusThread={layout.pendingFocusThreadId !== null && layout.pendingFocusThreadId === selectedThreadId}
                onAutoFocused={layout.handleFocusConsumed}
                onFork={branchMutations.handleFork}
                comments={comments}
                paused={selected?.status === "paused" || selected?.status === "suspended"}
                resuming={resuming}
                onResume={threadMutations.handleResume}
                onLoadEarlier={selection.loadEarlier}
              />
            )}
          </div>
        )}
        {!isSuperSelected && activeTab === "files" && (
          selectedThreadId ? (
            <FilesPane
              threadId={selectedThreadId}
              selectedPath={filesViewNow?.path}
              line={filesViewNow?.line}
              endLine={filesViewNow?.endLine}
              initialDir={filesNavNow?.path ?? ""}
              dirSeq={filesNavNow?.seq ?? 0}
              onOpenFile={openFile}
            />
          ) : (
            <div className={stream.scroll}><div className={stream.streamEmpty}>{t("先选一个 Thread，再查看工作区文件")}</div></div>
          )
        )}
        {/* 多终端 Tab 各是独立常驻 shell（实例键 tab:terminal:N）；非激活项只隐藏（active=false）保活连接与历史，切 Thread才整体卸载。 */}
        {(activeBranches.length > 0 || isSuperSelected) && selectedThreadId !== "" && (
          <TerminalAreas threadId={selectedThreadId} terminals={tabs.terminals} activeTerminal={activeTerminal} onInsert={threadMutations.handleInsertTerminalText} onSend={threadMutations.handleSendTerminalText} />
        )}
        {/* /btw 侧问浮层：挂在主区，不进消息流；Esc 关闭（在跑则先取消）。 */}
        {btw.open && <BtwPanel key={selectedThreadId || "none"} btw={btw} />}
        </div>
        </OpenFileContext.Provider>
      </main>
      {layout.panelMount && (
        <RightPanelMount tid={layout.panelMount.tid} width={layout.rightPanelWidth} panelOpen={showRightPanel} onResize={layout.handleRightPanelResize} onClose={layout.handleCloseRightPanel} onInsert={threadMutations.handleInsertTerminalText} onSend={threadMutations.handleSendTerminalText} />
      )}
      <StatusBar status={status} usage={selected?.usage ?? null} context={ctxInfo} git={showDiff || isSuperSelected ? null : gitStatus} workdir={selected?.workspaces?.[0]?.Path ?? ""} onChange={threadMutations.handleStatusBarChange} providers={providers} disabled={isSubSelected} isSubThread={isSubSelected} disabledHint={t("SubThread 模型请在设置的「默认模型」配，底栏只改 Thread")} canStop={selected?.status === "running"} stopping={stopping} onStop={threadMutations.handleStatusBarStop} canPause={selected?.status === "running"} pausing={pausing} onPause={threadMutations.handleStatusBarPause} gitBusy={gitBusy} gitAction={gitAction} onGitAction={handleGitAction} onOpenDiff={handleOpenDiff} inflight={inflight} btwAvailable={btw.running || btw.records.length > 0} btwOpen={btw.open} btwRunning={btw.running} onToggleBtw={selectedThreadId ? handleToggleBtw : undefined} />
      {settingsOpen && (
        <SettingsDialog
          online={online}
          providers={providers}
          onProvidersChange={setProviders}
          initialTab={settingsInitialTab}
          currentSelection={{ provider: status.provider, model: status.model }}
          switchDisabledReason={isSubSelected ? t("当前选中的是子线程，请在「默认模型」配") : undefined}
          onSwitchModel={threadMutations.handleSettingsSwitchModel}
          closeGuardRef={settingsCloseGuardRef}
          onClose={handleSettingsClose}
          branches={branches}
          archivedThreads={archivedThreads}
          allThreads={threads}
          onUnarchive={handleSettingsUnarchive}
          onUnarchiveBranch={handleSettingsUnarchiveBranch}
          onRequestClose={() => { if (settingsCloseGuardRef.current?.requestClose() === false) return; handleSettingsClose(); }}
        />
      )}
      {branchMutations.folderBrowserOpen && (
        <FolderBrowser
          online={online}
          onClose={branchMutations.handleCloseFolderBrowser}
          onSelect={branchMutations.handleFolderSelect}
          onTemp={branchMutations.handleTempBranch}
        />
      )}
      <ToastHost />
    </div>
  );
}
