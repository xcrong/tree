import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import Sidebar, { clampSidebarWidth } from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import MainTabs from "./components/MainTabs";
import { terminalMessageText } from "./components/tailDrafts";
import { insertIntoThread } from "./components/tailInsert";
import StatusBar from "./components/StatusBar";
import type { Branch, DefaultsInfo, ProviderInfo, StatusInfo, Thread } from "./types";
import {
  archiveThread,
  compactThread,
  createBranch,
  createThread,
  deleteBranch,
  deleteThread,
  forkThread,
  setThreadProvider,
  getThread,
  getDefaults,
  interruptThread,
  listBranches,
  pickNativeDir,
  promptThread,
  steerThread,
  switchProvider,
  toErrorMessage,
  newIdempotencyKey,
  type PromptBlock,
} from "./api/client";
import { collectSubtreeIds, displayOrder, landBranchSummaries, landThreadFull, loadBranchThreads, neighborAfterArchive, neighborAfterDelete, partitionArchived } from "./api/threads";
import { forgetTerminalStatus, unarchivedStatus } from "./utils/threadStatus";
import { removeThreadSubtree } from "./utils/threadDelete";
import { log } from "./log";
import ToastHost from "./components/Toast";
import { Icon } from "./components/icons";
import { LazyFallback, ManualBranchForm, MobileModelSelect, RightPanelMount, SettingsDialog, TerminalAreas, ThreadMainEmpty, clampRightPanelWidth, computeSubSummary, useManualBranch } from "./components/AppChrome";
import { showToast } from "./utils/toast";
import type { SettingsCloseGuard, SettingsTab } from "./components/Settings";
import { useLiveFeed } from "./hooks/useLiveFeed";
import { useInflight } from "./hooks/useInflight";
import { useThreadTabActions } from "./hooks/useThreadTabActions";
import { threadIdFromHash, useAppPersistence } from "./hooks/useAppPersistence";
import { useAppStartup } from "./hooks/useAppStartup";
import { useGitContextPolling } from "./hooks/useGitContextPolling";
import { GitBusyContext, useGitBusyGate } from "./hooks/useGitBusyGate";
import { usePanelFocus } from "./hooks/usePanelFocus";
import { useRightPanelMount, useWideScreen } from "./hooks/useRightPanelMount";
import { useMirrorRef } from "./hooks/useMirrorRef";
import { deriveModelSelection } from "./utils/modelSelection";
import { EMPTY_LIVE_BUF } from "./hooks/liveBuf";
import {
  armCenterCard,
  forgetScroll,
  takeEntryCard,
  useScrollMemory,
} from "./hooks/useScrollMemory";
import {
  OPEN_BRANCHES_KEY,
  RE_BUILTIN_COMPACT,
  RE_BUILTIN_NEW,
  RIGHT_PANEL_WIDTH_KEY,
  SEL_THREAD_KEY,
  SIDEBAR_KEY,
  SIDEBAR_WIDTH_KEY,
  readString,
  readStringList,
} from "./utils/appStorage";
import {
  activateTab,
  loadTabsByThread,
  resolveThreadTabs,
  setThreadPanelOpen,
  withoutThreadTabs,
  type ThreadTabs,
} from "./utils/mainView";

// Git 视图懒加载拆出首屏包（设置/终端/右面板的懒加载与展示块在 AppChrome）；
// 挂载语义不变——Suspense 只在首次挂载 suspend 时出 fallback。
const GitView = lazy(() => import("./components/GitView"));

export default function App() {
  // branches=Branch 列表；threads=已展开多个 Branch的 Thread并集（含 SubThread，用 parentThreadId 区分）。
  const [branches, setBranches] = useState<Branch[]>([]);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [openBranchIds, setOpenBranchIds] = useState<string[]>(() => readStringList(OPEN_BRANCHES_KEY));
  const [sidebarOpen, setSidebarOpen] = useState(() => {
    // 手机上侧栏是抽屉：默认关并唤出，不沿用桌面展开偏好（回桌面再恢复）。
    if (window.matchMedia("(max-width: 768px)").matches) return false;
    return readString(SIDEBAR_KEY) !== "0";
  });
  // 侧栏展开宽度：拖拽改宽即写，收起态不参与 grid（collapsed 恒 48px）。
  const [sidebarWidth, setSidebarWidth] = useState(() => clampSidebarWidth(Number(readString(SIDEBAR_WIDTH_KEY))));
  // 右侧终端面板开合按 Thread 存（tabs.panelOpen，与终端 Tab 同一隔离口径）；宽度是看屏习惯，全局落盘。
  const [rightPanelWidth, setRightPanelWidth] = useState(() => clampRightPanelWidth(Number(readString(RIGHT_PANEL_WIDTH_KEY))));
  // 各 Thread的 Tab 记忆（列表 + 选中项）：切选中即恢复该 Thread的一套，改 Tab 只写当前 Thread一项。
  const [tabsByThread, setTabsByThread] = useState<Record<string, ThreadTabs>>(() => loadTabsByThread());
  // 选中初值：落地 hash 优先于 localStorage（分享链接直达）；useAppStartup 启动恢复只认
  // localStorage、会在摘要到达后覆写此处初值，故 ready 后须按当前 hash 纠正一次（见下方恢复 effect）。
  const [selectedThreadId, setSelectedThreadId] = useState(
    () => threadIdFromHash(window.location.hash) || readString(SEL_THREAD_KEY),
  );
  // 移动端侧栏新建后的输入聚焦：只记刚建出的 thread id，TailInput 聚焦一次即消费清掉；
  // 桌面端不设值，保持原行为；切 Thread回看旧 thread 不会再抢焦点。
  const [pendingFocusThreadId, setPendingFocusThreadId] = useState<string | null>(null);
  const tabs = resolveThreadTabs(tabsByThread, selectedThreadId);
  const rightPanelOpen = tabs.panelOpen;
  const wideScreen = useWideScreen();
  // 面板目标态（列宽用）；实际挂载由 useRightPanelMount 延迟卸载管。
  const showRightPanel = rightPanelOpen && wideScreen && selectedThreadId !== "" && branches.length > 0;
  const panelMount = useRightPanelMount(showRightPanel, selectedThreadId);
  const { restoreFocusAfterPanelClose } = usePanelFocus({
    selectedThreadId,
    tabsByThread,
    setPendingFocusThreadId,
  });
  const activeTab = tabs.active;
  const activeTerminal = activeTab !== "thread" && activeTab !== "diff" ? activeTab : null;
  const { handleActivateTab, handleOpenDiff, handleAddTerminal, handleCloseTab } = useThreadTabActions(
    selectedThreadId,
    setTabsByThread,
  );
  // 已拉过摘要的Branch（区分"空 Branch"与"未加载"，避免重复拉摘要）。
  const loadedRef = useRef<Set<string>>(new Set());
  // 每 Branch 展开请求代次：删除/收起时递增，令在途响应回到时失效（防幽灵 Thread 行）。
  const branchLoadGenRef = useRef(new Map<string, number>());
  const bumpBranchLoadGen = useCallback((id: string) => {
    branchLoadGenRef.current.set(id, (branchLoadGenRef.current.get(id) ?? 0) + 1);
  }, []);
  // 切 Thread 补拉飞行态：getThread 在途的目标 tid（""=不在拉），底部加载动画据此显隐；
  // seq 闸防快速连切时旧请求回来把新请求的指示提前熄掉。
  const [switchingThreadId, setSwitchingThreadId] = useState("");
  const [switchRetrySeq, setSwitchRetrySeq] = useState(0);
  const switchingSeqRef = useRef(0);
  const switchRetryRef = useRef(new Map<string, number>());
  // messages 驻留 LRU：MRU 在前、上限 3；threads 长期只存摘要，选中+最近 3 个才常驻全量。
  const recentRef = useRef<string[]>([]);
  // 选中补拉在飞集合：同一 id 已在飞时 effect 重跑不再双发（不同 id 可并行，seq 只管指示灯）。
  const inFlightRef = useRef<Set<string>>(new Set());
  // 最新快照镜像：异步回调里同步读，不靠闭包旧值（与 useLiveFeed 的 threadsRef 同口径）。
  // 选中补拉 effect 在下面声明，镜像同步先于它跑，同轮 effect 读到的就是最新快照。
  const threadsRef = useMirrorRef(threads);
  const branchesRef = useMirrorRef(branches);
  const openBranchIdsRef = useMirrorRef(openBranchIds);
  const selectedRef = useMirrorRef(selectedThreadId);
  const touchRecent = useCallback((id: string) => {
    if (!id) return;
    recentRef.current = [id, ...recentRef.current.filter((x) => x !== id)].slice(0, 3);
  }, []);
  // 驻留保活集：LRU 最近 3 个 ∪ 当前选中（选中永远保驻，哪怕刚被挤出 LRU）。
  const residentKeepIds = useCallback((): Set<string> => {
    const keep = new Set(recentRef.current);
    if (selectedRef.current) keep.add(selectedRef.current);
    return keep;
  }, []);
  // 事件订阅起点（启动快照的 X-Event-Cursor）：undefined=启动快照还没回来，此时不建 SSE。
  // 只在启动链里写一次，之后不变（自动重连靠浏览器回带 Last-Event-ID）。
  const [eventCursor, setEventCursor] = useState<string | undefined>(undefined);
  const [online, setOnline] = useState(false);
  const [sending, setSending] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [defaults, setDefaults] = useState<DefaultsInfo | null>(null);
  // backend 瞬时文案独立状态；provider/model/effort 由下方直派生，不再混写同一对象。
  const [backendText, setBackendText] = useState("连接中…");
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
  // 底栏停止按钮飞行态：防重入，SSE thread.interrupted 回来后 useLiveFeed 置 cancelled。
  const [stopping, setStopping] = useState(false);
  // 新建 Branch 等待态：点“新建 Branch”即弹系统框，true 时禁用入口防重入；取消静默收场。
  const [branchPicking, setBranchPicking] = useState(false);
  // 软件更新小红点：启动空闲调一次 fetchVersion（失败静默不打扰），
  // 有更新时在设置齿轮上打点；进设置页再按需 force 刷新（见 UpdateSection）。
  const [hasUpdate, setHasUpdate] = useState(false);
  // hash 同步的跨 hook 协调 ref：ready 镜像由 useAppStartup 之后的 effect 写（本 hook 的
  // effect 在同 commit 先跑，ready 当帧仍按启动中口径）；apply 标记由 hash 读侧置位、
  // useAppPersistence 写侧消费。hashRestoredRef 保证落地 hash 只在 ready 后纠正一次。
  const startupReadyRef = useRef(false);
  const hashApplyRef = useRef(false);
  const hashRestoredRef = useRef(false);
  useAppPersistence({
    openBranchIds,
    sidebarOpen,
    sidebarWidth,
    rightPanelWidth,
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
    setBackendText,
    setBranches,
    setOpenBranchIds,
    loadedRef,
    onThreadGone: removeThreadTabs,
    residentKeep: residentKeepIds,
  });

  // 清某Thread live 残留：非 running 的全量落库时顺手清（防终态拉取失败/前导空白留下的幽灵小树林）。
  const clearLiveFor = useCallback(
    (id: string) => {
      setLiveMap((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
    },
    [setLiveMap],
  );

  // 选中驻留保障：统管所有直达 setSelectedThreadId 的路径（点选/删除邻位/归档邻位/删 Branch回落/启动恢复/SSE 回落）。
  // 驻留命中只 touchRecent+清幽灵+关指示灯不发请求；未驻留才补拉全量并按 LRU 剥离其余。
  // 依赖另加 threads.length：启动恢复选中时 selected 初值即存档值不会变化，摘要到达（长度 0→N）须能触发补拉，
  // 驻留命中/在飞守卫保证其余长度变化（新建/删除）重跑时不双发不误拉。
  useEffect(() => {
    if (!selectedThreadId) return;
    touchRecent(selectedThreadId);
    const cur = threadsRef.current.find((t) => t.id === selectedThreadId);
    if (!cur) return;
    if (cur.messages !== undefined) {
      if (cur.status !== "running") clearLiveFor(selectedThreadId);
      switchingSeqRef.current += 1;
      setSwitchingThreadId("");
      return;
    }
    if (inFlightRef.current.has(selectedThreadId)) return;
    inFlightRef.current.add(selectedThreadId);
    const seq = ++switchingSeqRef.current;
    setSwitchingThreadId(selectedThreadId);
    const settle = () => {
      if (switchingSeqRef.current === seq) setSwitchingThreadId("");
    };
    getThread(selectedThreadId)
      .then((full) => {
        inFlightRef.current.delete(selectedThreadId);
        switchRetryRef.current.delete(selectedThreadId);
        touchRecent(selectedThreadId);
        const keep = residentKeepIds();
        keep.add(full.id);
        setThreads((prev) => landThreadFull(prev, full, { keep }));
        if (full.status !== "running") clearLiveFor(selectedThreadId);
        settle();
      })
      .catch((err) => {
        inFlightRef.current.delete(selectedThreadId);
        settle();
        log.warn("app.select_refetch_failed", `选中补拉全量失败，保留摘要态 id=${selectedThreadId}（下次切入再试）`, err);
        const id = selectedThreadId;
        const n = (switchRetryRef.current.get(id) ?? 0) + 1;
        switchRetryRef.current.set(id, n);
        if (n <= 2) {
          window.setTimeout(() => {
            if (selectedRef.current !== id) return;
            if (threadsRef.current.find((t) => t.id === id)?.messages !== undefined) return;
            setSwitchRetrySeq((s) => s + 1);
          }, 2000);
        }
      });
  }, [selectedThreadId, threads.length, switchRetrySeq, touchRecent, residentKeepIds, clearLiveFor]);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const scrollRevision = selectedThreadId
    ? `${threads.find((t) => t.id === selectedThreadId)?.messages?.length ?? -1}:${threads.find((t) => t.id === selectedThreadId)?.status ?? ""}`
    : "none";
  useScrollMemory(scrollRef, selectedThreadId, activeTab === "thread", scrollRevision);

  // 写操作闸门提到 App 层：底栏推拉与 GitView 各页写操作共用同一把（Provider 下发），防并发撞 409。
  const gitGate = useGitBusyGate();
  const { gitStatus, ctxInfo, gitBusy, gitAction, handleGitAction } = useGitContextPolling({ online, selectedThreadId, gate: gitGate });

  const { startupState } = useAppStartup({
    setOnline,
    setProviders,
    setDefaults,
    setBackendText,
    setBranches,
    setOpenBranchIds,
    setThreads,
    setSelectedThreadId,
    setHasUpdate,
    loadedRef,
    setEventCursor,
  });

  // ready 镜像（写给 useAppPersistence 的启动中守卫）：effect 声明在 persistence 之后，
  // 同 commit 里 persistence 的 effect 先读旧值、随后本 effect 才翻转，ready 当帧的选中
  // 变化继续走启动中口径（保落地 hash / replace 对齐），绝不在此帧 pushState 添历史条目。
  useEffect(() => {
    startupReadyRef.current = startupState === "ready";
  }, [startupState]);
  // 落地 hash 纠正（只一次）：useAppStartup 的恢复只认 localStorage，已可能把选中覆写成
  // 存档 Thread 或首个 Thread；ready 当帧读当前 hash——命中已加载摘要才切过去（与初值同
  // 口径的 hash 优先），未命中（不存在/摘要未加载）降级空态并 replace 掉坏 hash，等后续
  // 校验 effect 不再重复处理。置标记前先比对选中，保证标记必被写侧消费、不残留误判。
  useEffect(() => {
    if (startupState !== "ready" || hashRestoredRef.current) return;
    hashRestoredRef.current = true;
    const hashId = threadIdFromHash(window.location.hash);
    if (!hashId) return;
    if (threadsRef.current.some((t) => t.id === hashId)) {
      if (hashId !== selectedRef.current) {
        hashApplyRef.current = true;
        setSelectedThreadId(hashId);
      }
      return;
    }
    if (selectedRef.current !== "") {
      hashApplyRef.current = true;
      setSelectedThreadId("");
    } else {
      // 选中已空（含启动回落空库）：状态不变不会触发写侧 effect，直接 replace 坏 hash。
      window.history.replaceState(null, "", "#/");
    }
  }, [startupState]);
  // hash 失效兜底：ready 且摘要已到齐后，选中项不在已加载并集（hash 指向不存在 Thread、
  // 或其 Branch 未展开摘要未加载）即降级空态选择，不白屏；清选走 apply 标记让写侧 replace，
  // 不 push 历史。正常点选/新建/删除回落的选中恒在并集内，不误清。
  useEffect(() => {
    if (startupState !== "ready" || !selectedThreadId) return;
    if (threads.some((t) => t.id === selectedThreadId)) return;
    hashApplyRef.current = true;
    setSelectedThreadId("");
  }, [startupState, threads, selectedThreadId]);

  const { active: activeThreads, archived: archivedThreads } = useMemo(
    () => partitionArchived(threads),
    [threads],
  );

  const selected = useMemo(
    () => threads.find((t) => t.id === selectedThreadId),
    [threads, selectedThreadId],
  );
  // 当前 Branch：选中 Thread所在 Branch 优先，回退首个展开 Branch，再回退首个 Branch；无 Branch即 undefined。
  const activeBranch = useMemo(
    () =>
      (selected ? branches.find((b) => b.id === selected.branchId) : undefined) ??
      branches.find((b) => b.id === openBranchIds[0]) ??
      branches[0],
    [branches, openBranchIds, selected],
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
    () => ({ ...derivedSelection, backend: backendText }),
    [derivedSelection, backendText],
  );
  // 选 Thread：回父居中武装（内注）+ 切选中 + touch LRU，补拉/清幽灵/开关切换指示由驻留保障 effect 统一接管。
  const handleSelectThread = useCallback(
    (id: string) => {
      // 回父居中（武装语义见 useScrollMemory 回父居中武装）：子→父时武装入口卡居中——
      // 从 spawn 卡进入居中 spawn 卡、从 done 卡进入居中 done 卡，无入口卡（侧栏直达）默认 spawn；
      // 必经此单入口，底部回父钮与侧栏点父行同覆盖。
      // refs 读最新选中保回调身份稳定（进 ThreadHistory memo 比较的 onOpenThread 不可随线程表刷新）。
      const current = threadsRef.current.find((t) => t.id === selectedRef.current);
      if (current?.parentThreadId === id) {
        armCenterCard(id, current.id, takeEntryCard(id, current.id) ?? "spawn");
      }
      touchRecent(id);
      setSelectedThreadId(id);
      // 手机抽屉里选完即回主区（桌面侧栏常驻，不关）。
      if (window.matchMedia("(max-width: 768px)").matches) setSidebarOpen(false);
    },
    [touchRecent],
  );

  // Branch 节点开合：纯节点操作，不碰主视图选中；首次展开懒加载该 Branch摘要并入并集。
  const handleToggleBranch = useCallback(async (id: string) => {
    const isOpen = openBranchIds.includes(id);
    if (isOpen) {
      bumpBranchLoadGen(id);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    setOpenBranchIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    if (loadedRef.current.has(id)) return;
    const target = branches.find((b) => b.id === id);
    const gen = (branchLoadGenRef.current.get(id) ?? 0) + 1;
    branchLoadGenRef.current.set(id, gen);
    // loadBranchThreads 走摘要接口，返回空即该 Branch暂无 Thread；拉取失败回滚展开态以便重试。
    let summaries: Thread[];
    try {
      summaries = (await loadBranchThreads(target)).threads;
    } catch (e) {
      if (branchLoadGenRef.current.get(id) !== gen) return;
      log.warn("app.expand_branch_failed", `展开 Branch 拉摘要失败 branch=${id}`, e);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    // 在途期间该 Branch 可能已被本地/SSE 删除或收起：复核代次、分支存在与展开态再落地。
    if (
      branchLoadGenRef.current.get(id) !== gen ||
      !branchesRef.current.some((b) => b.id === id) ||
      !openBranchIdsRef.current.includes(id)
    ) return;
    loadedRef.current.add(id);
    setThreads((prev) => landBranchSummaries(prev, id, summaries));
  }, [branches, openBranchIds, bumpBranchLoadGen]);

  // 刷 Branch 元数据真值（threadIds + activeThreadCount）：归档/取消归档与删除后后端已落盘，
  // 重拉一次即收敛，避免本地按事件增量推计数在多端/级联下漂移。
  const refreshBranches = useCallback(() => {
    listBranches()
      .then((brs) => setBranches(brs))
      .catch((e) => log.warn("app.branches_refresh_failed", "刷新 Branch 列表失败，保留本地状态", e));
  }, []);

  // 新建 Branch 成功落点（原生框与手动回落共用）：追加进列表、展开、标记已加载。
  const adoptCreatedBranch = useCallback((nb: Branch) => {
    setBranches((prev) => [...prev, nb]);
    setOpenBranchIds((prev) => (prev.includes(nb.id) ? prev : [...prev, nb.id]));
    loadedRef.current.add(nb.id);
  }, []);
  // 手动回落建 Branch（状态与提交在 AppChrome.useManualBranch）：原生框失败时由此展开表单，pick 处理沿用同组 setter。
  const manualBranch = useManualBranch(adoptCreatedBranch, () => setBackendText("connected（/api）"));
  const { open: manualBranchOpen, setOpen: setManualBranchOpen, path: manualBranchPath, setPath: setManualBranchPath, error: manualBranchError, setError: setManualBranchError, submitting: manualBranchSubmitting, submitPath: handleCreateBranchManual, submitTemp: handleCreateTempBranch, cancel: handleCancelManualBranch } = manualBranch;

  // 新建 Branch：直接拉系统框，选定即建 Branch（标题后端取目录名），成功追加并展开；
  // 取消静默收场。原生框本身失败（无桌面/缺 zenity 等后端回 501）时原位展开手动路径回落；
  // 已选定路径后的建 Branch 失败仍走底栏 backend 展示。返回新建 Branch，无新建返回 null。
  const handlePickAndCreateBranch = useCallback(async (): Promise<Branch | null> => {
    if (!online || branchPicking) return null;
    setBranchPicking(true);
    setBackendText("等待系统选择…");
    // pick 阶段标记：原生框抛错（含后端 501）时仍为 true，走手动回落；选定路径后建 Branch 的失败不走回落。
    let pickFailed = true;
    try {
      const picked = await pickNativeDir();
      pickFailed = false;
      if (picked.cancelled || typeof picked.path !== "string" || picked.path === "") {
        setBackendText("connected（/api）");
        return null;
      }
      const nb = await createBranch({ path: picked.path });
      adoptCreatedBranch(nb);
      setBackendText("connected（/api）");
      return nb;
    } catch (e) {
      if (pickFailed) {
        log.warn("app.pick_native_dir_failed", "原生目录选择失败，展开手动路径输入", e);
        setManualBranchError("");
        setManualBranchOpen(true);
        setBackendText("connected（/api）");
        return null;
      }
      log.warn("app.create_branch_failed", "新建 Branch 失败", e);
      setBackendText(`新建 Branch 失败：${toErrorMessage(e)}`);
      return null;
    } finally {
      setBranchPicking(false);
    }
  }, [online, branchPicking, adoptCreatedBranch]);

  // 新建 Thread：主只用显式。继承选中 Thread 显式；无选中则用底栏现值兜底，保证新 Thread 必有显式。
  // 空标题后端回退占位，首轮成功后自动改写。工作区不再前端绑定，后端从 Branch 快照派生。
  // 无 Branch（空库）时先引导新建 Branch，不自动建 Branch。
  const handleCreate = useCallback(async (branchId?: string): Promise<boolean> => {
    if (!online) return false;
    let bid = branchId ?? activeBranch?.id ?? branches[0]?.id ?? "";
    if (!bid) {
      const nb = await handlePickAndCreateBranch();
      if (!nb) return false;
      bid = nb.id;
    }
    try {
      // 子选中时新建主：用父主显式（子无模型权），无父则用底栏现值，保证必有显式。
      const parent = selected?.parentThreadId ? threads.find((x) => x.id === selected.parentThreadId) : undefined;
      const effProvider = parent?.providerId || (!selected?.parentThreadId ? selected?.providerId : undefined) || status.provider;
      const effModel = parent?.model || (!selected?.parentThreadId ? selected?.model : undefined) || status.model;
      const effEffort = parent?.thinkingEffort ?? (!selected?.parentThreadId ? selected?.thinkingEffort : undefined) ?? status.thinkingEffort ?? "";
      const nt = await createThread(bid, {
        ...(effProvider ? { providerId: effProvider } : {}),
        ...(effModel ? { model: effModel } : {}),
        thinkingEffort: effEffort,
      });
      setBranches((prev) => prev.map((b) =>
        b.id === bid && !b.threadIds.includes(nt.id)
          ? { ...b, threadIds: [...b.threadIds, nt.id], activeThreadCount: b.activeThreadCount + 1 }
          : b));
      // 多个 Branch 并集：建 Branch展开（防收起看不见），新 Thread 直接并入，主视图切过去。
      setOpenBranchIds((prev) => (prev.includes(bid) ? prev : [...prev, bid]));
      loadedRef.current.add(bid);
      touchRecent(nt.id);
      setThreads((prev) => landThreadFull(prev, nt, { keep: residentKeepIds(), upsert: true }));
      setSelectedThreadId(nt.id);
      // 手机抽屉里新建即回主区并聚焦输入（桌面侧栏常驻，不关不抢焦点）。
      if (window.matchMedia("(max-width: 768px)").matches) {
        setSidebarOpen(false);
        setPendingFocusThreadId(nt.id);
      }
      setBackendText("connected（/api）");
      return true;
    } catch (e) {
      log.warn("app.create_thread_failed", "新建 Thread 失败 branch=" + bid, e);
      setBackendText(`新建失败：${toErrorMessage(e)}`);
      return false;
    }
  }, [online, selected, activeBranch, branches, threads, status, handlePickAndCreateBranch, touchRecent, residentKeepIds]);

  // Fork 是写操作：同一按钮快速连点只允许一个请求在途，避免创建多个重复 Thread。
  const forkInFlightRef = useRef(false);

  // 从某条用户消息分叉：后端新建主 Thread 并继承前缀；复用新建的落点逻辑
  //（Branch 关联展开、landThreadFull、切选中），另切回 thread Tab 并聚焦输入框，不自动发送。
  const handleFork = useCallback(async (sourceId: string, messageIndex: number) => {
    if (forkInFlightRef.current) return;
    forkInFlightRef.current = true;
    try {
      const nt = await forkThread(sourceId, messageIndex, newIdempotencyKey());
      setBranches((prev) => prev.map((b) =>
        b.id === nt.branchId && !b.threadIds.includes(nt.id)
          ? { ...b, threadIds: [...b.threadIds, nt.id], activeThreadCount: b.activeThreadCount + 1 }
          : b));
      setOpenBranchIds((prev) => (prev.includes(nt.branchId) ? prev : [...prev, nt.branchId]));
      loadedRef.current.add(nt.branchId);
      touchRecent(nt.id);
      setThreads((prev) => landThreadFull(prev, nt, { keep: residentKeepIds(), upsert: true }));
      setSelectedThreadId(nt.id);
      setTabsByThread((prev) => activateTab(prev, nt.id, "thread"));
      setPendingFocusThreadId(nt.id);
      setBackendText("connected（/api）");
    } catch (e) {
      log.warn("app.fork_thread_failed", `从消息分叉失败 thread=${sourceId} index=${messageIndex}`, e);
      showToast(`分叉失败：${toErrorMessage(e)}`, "error");
    } finally {
      forkInFlightRef.current = false;
    }
  }, [touchRecent, residentKeepIds]);

  // 删除已过 Sidebar 就地弹窗两步确认，此处直接执行；
  // 级联语义：DELETE Thread 删整棵子树（SubThread 一并删），本地同步摘除整棵子树，SSE thread.deleted 兜底。
  // DELETE 要做磁盘级联删除，await 期间 SSE 可能已写入新 Thread/增量消息；回写一律走函数式更新，
  // 子树集与展示序以最新快照重算，不用点击那一刻的 threads/branches 闭包整表回写（否则并发新增被回滚）。
  const handleDelete = useCallback(
    async (id: string) => {
      try {
        await deleteThread(id);
      } catch (e) {
        log.warn("app.delete_thread_failed", `删除 Thread 失败 id=${id}`, e);
        showToast(`删除失败：${toErrorMessage(e)}`, "error");
        return;
      }
      // 副作用（tabs/滚动/最近）用最新快照算一次 drop；列表过滤在 updater 里按 prev 再算，
      // 晚到的子线程也不会漏摘。DELETE 已成功，此刻 state 里剩下的该子树条目就是本地要补摘的部分。
      const { drop } = removeThreadSubtree(threadsRef.current, id);
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      for (const did of drop) forgetTerminalStatus(did);
      removeThreadTabs(drop);
      setThreads((prev) => removeThreadSubtree(prev, id).next);
      refreshBranches();
      // 焦点落到展示序里紧挨着上面的存活项（删首个则取下面），不再跳首个。
      // 归档区删除选中归档项：该项不在活跃序内 neighbor 为空，回落活跃序首项。
      // 焦点只从侧栏可见（已展开）Branch 的展示序里回落，防落到未展开 Branch 的不可见 Thread。
      // 展示序同样按最新快照算，避免并发新建/删除让邻位错位。
      const visibleBranches = branchesRef.current.filter((b) => openBranchIds.includes(b.id));
      const order = displayOrder(visibleBranches, threadsRef.current);
      const focus = neighborAfterDelete(order, drop, id) || order[0]?.id || "";
      setSelectedThreadId((prev) => (drop.has(prev) ? focus : prev));
    },
    [openBranchIds, removeThreadTabs, refreshBranches],
  );

  // 删 Branch 已过 Sidebar 就地弹窗两步确认，此处直接执行；
  // 级联语义：DELETE Branch 删 Branch 下整棵子树，本地同步摘 Branch + 摘其下 Thread，SSE branch.deleted 兜底跨端。
  // 同 handleDelete：await 期间 SSE 可能已并发摘除/新增，回写全走函数式更新，
  // 子树集与展示序按最新快照算，不用点击时的 branches/threads 闭包整表回写。
  const handleDeleteBranch = useCallback(
    async (branchId: string) => {
      if (!branchesRef.current.some((b) => b.id === branchId)) return;
      try {
        await deleteBranch(branchId);
      } catch (e) {
        log.warn("app.delete_branch_failed", "删除 Branch 失败 branch=" + branchId, e);
        setBackendText(`删除 Branch 失败：${toErrorMessage(e)}`);
        return;
      }
      // 递增该 Branch 的加载代次：在途展开响应回到时一看代次就不落地。
      bumpBranchLoadGen(branchId);
      const drop = new Set(
        threadsRef.current.filter((t) => t.branchId === branchId).map((t) => t.id),
      );
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      for (const did of drop) forgetTerminalStatus(did);
      removeThreadTabs(drop);
      setBranches((prev) => prev.filter((b) => b.id !== branchId));
      setThreads((prev) => prev.filter((t) => t.branchId !== branchId));
      setOpenBranchIds((prev) => prev.filter((id) => id !== branchId));
      loadedRef.current.delete(branchId);
      // 选中落到被删 Branch 时切到展示序首个存活项，无存活即清空。
      // 并发新增到该 Branch 的 Thread 不在 drop 里，故按当前快照的 branchId 判定；
      // 已被 SSE 摘掉的选中项（快照里找不到）也一并回落，不留悬空 id。
      // 焦点只从侧栏可见（已展开）Branch 的展示序里回落，防落到未展开 Branch 的不可见 Thread。
      const nextBranches = branchesRef.current.filter((b) => b.id !== branchId);
      const nextThreads = threadsRef.current.filter((t) => t.branchId !== branchId);
      const visibleBranches = nextBranches.filter((b) => openBranchIds.includes(b.id));
      const focus = displayOrder(visibleBranches, nextThreads)[0]?.id ?? "";
      setSelectedThreadId((prev) => {
        if (prev === "") return prev;
        const cur = threadsRef.current.find((t) => t.id === prev);
        return !cur || cur.branchId === branchId ? focus : prev;
      });
      setBackendText("connected（/api）");
    },
    [openBranchIds, removeThreadTabs, bumpBranchLoadGen],
  );

  const handleArchive = useCallback(
    async (id: string, archived: boolean) => {
      try {
        await archiveThread(id, archived);
      } catch (e) {
        log.warn("app.archive_thread_failed", `${archived ? "归档" : "取消归档"} Thread 失败 id=${id}`, e);
        showToast(`${archived ? "归档" : "取消归档"}失败：${toErrorMessage(e)}`, "error");
        return;
      }
      // 与后端同口径：顶层目标整棵子树翻转，SubThread 目标单条翻转。
      setThreads((prev) => {
        const target = prev.find((t) => t.id === id);
        const subtree = target && !target.parentThreadId ? collectSubtreeIds(prev, id) : new Set([id]);
        return prev.map((t) =>
          subtree.has(t.id)
            ? { ...t, status: archived ? ("archived" as const) : unarchivedStatus(t.id, t.status) }
            : t,
        );
      });
      getThread(id)
        .then((full) => {
          const keep = residentKeepIds();
          setThreads((prev) => landThreadFull(prev, full, { keep }));
        })
        .catch((e) => log.warn("app.archive_refetch_failed", `归档后补拉失败 id=${id}`, e));
      refreshBranches();
      if (archived) {
        // 归档可能级联到子树：当前正在看的可以是目标本身，也可以是它的 SubThread。
        // 只在焦点受影响时回落，避免把无关的当前 Thread 切走；归档区不承载主视图焦点。
        const focus = neighborAfterArchive(branchesRef.current, threadsRef.current, id, selectedRef.current);
        if (focus !== null) setSelectedThreadId(focus);
      }
    },
    [residentKeepIds, refreshBranches],
  );

  // 状态栏=主模型（只改 Thread 显式）：子选中禁用。
  // 主：PUT /provider 改显式为唯一来源；POST /current 仅同步运行时快照做展示，不参与 Thread 主解析。
  // 返回契约：true=成功、string=失败原文（由调用方落面：底栏写 backendText、设置页直显弹窗内联错误，
  // 本函数不再自写底栏/Toast 免双报）、false=无原文失败（离线/同项/空 provider 等无-op 守卫）。
  const switchMainModel = useCallback(
    async (next: StatusInfo): Promise<boolean | string> => {
      // 选择三字段已改为直派生：本函数只做后端写入（PUT/切快照），成功回写 threads/providers
      // 后派生自更新，下拉不再乐观双写；失败原文经返回值透传，三字段保持后端真值。
      if (!online) {
        return false;
      }
      if (selected?.parentThreadId) {
        return "SubThread 模型请在设置的「子线程默认」配";
      }
      if (
        next.provider === status.provider &&
        next.model === status.model &&
        (next.thinkingEffort ?? "") === (status.thinkingEffort ?? "")
      ) {
        return false;
      }
      if (!next.provider) {
        return false;
      }
      // 只改思考强度：不重切运行时快照，直接 PUT 三字段（provider/model 带现值以免误清/误改）。
      if (next.provider === status.provider && next.model === status.model) {
        if (!selectedThreadId) {
          return false;
        }
        try {
          const updated = await setThreadProvider(selectedThreadId, next.provider, next.model, next.thinkingEffort ?? "");
          setThreads((prev) => landThreadFull(prev, updated, { keep: residentKeepIds() }));
          return true;
        } catch (e) {
          log.warn("app.thinking_effort_failed", "思考强度修改失败 thread=" + selectedThreadId, e);
          return `思考强度未改：${toErrorMessage(e)}`;
        }
      }
      try {
        const info = await switchProvider(next.provider, next.model ? next.model : undefined);
        const infoModel = info.model ?? "";
        setProviders((prev) => {
          const updated = prev.map((p) => ({ ...p, current: p.id === info.id }));
          if (!updated.some((p) => p.id === info.id)) {
            updated.push({ ...info, current: true });
          }
          return updated.map((p) => (p.id === info.id ? { ...p, ...info, current: true } : p));
        });
        if (selectedThreadId) {
          try {
            const updated = await setThreadProvider(selectedThreadId, info.id, infoModel, next.thinkingEffort ?? "");
            setThreads((prev) => landThreadFull(prev, updated, { keep: residentKeepIds() }));
          } catch (e) {
            log.warn("app.thread_model_failed", "Thread 模型修改失败 thread=" + selectedThreadId + " provider=" + info.id + " model=" + infoModel, e);
            return `Thread 模型未改：${toErrorMessage(e)}`;
          }
        }
        return true;
      } catch (e) {
        log.warn("app.provider_switch_failed", `切换 provider 失败 provider=${next.provider} model=${next.model ?? ""}`, e);
        return `切换失败：${toErrorMessage(e)}`;
      }
    },
    [online, status, selected, selectedThreadId, residentKeepIds],
  );
  const handleStatusChange = useCallback(
    (next: StatusInfo) => {
      // 底栏面：switchMainModel 只透传原文，本入口落 backendText（设置页入口则由 Settings 内联直显，不写底栏免双报）。
      void switchMainModel(next).then((r) => {
        if (typeof r === "string" && r !== "") setBackendText(r);
      });
    },
    [switchMainModel],
  );
  // 设置页模型点击与底栏右下角同口径：同一三步链（切快照+改当前 Thread 显式），
  // 思考强度沿用当前选择；当前选中组合由 Settings 的 currentSelection 禁点同项。
  const handleSettingsSwitchModel = useCallback(
    (providerId: string, model: string) =>
      switchMainModel({ provider: providerId, model, thinkingEffort: derivedSelection.thinkingEffort, backend: backendText }),
    [switchMainModel, derivedSelection, backendText],
  );

  // 发送：内置 /new 与 /compact 先拦截（不进 prompt/steer），其余空闲走 prompt、跑中走 steer。
  // 返回成功与否供 TailInput 决定清稿与否：成功 true（TailInput 才清），失败 false 留稿。
  // stopping 飞行中禁发（底栏停止与发送互斥）；sending 仍是全局短闸。
  const handleSend = useCallback(
    async (blocks: PromptBlock[]): Promise<boolean> => {
      if (sending || stopping || blocks.length === 0) return false;
      // 内置命令只看首个 text 块（trim 后），避免正文里提到 /new、/compact 时误触发。
      const first = blocks.find((b) => b.kind === "text")?.text?.trim() ?? "";
      // /new：后跟空格/参数一律忽略，同 Branch 新建 Thread（复用 handleCreate 的模型继承与切选中逻辑）。
      if (RE_BUILTIN_NEW.test(first)) {
        return await handleCreate(activeBranch?.id);
      }
      // /compact[ soft]：默认（空/snapshot/local）走无 LLM 本地归档，soft 才传 mode 走 LLM 摘要；成功后拉全量刷新，失败展示后端文案。
      if (RE_BUILTIN_COMPACT.test(first) && selected) {
        const arg = first.slice("/compact".length).trim().toLowerCase();
        const mode = arg === "soft" ? "soft" : undefined;
        setBackendText("compact 中…");
        try {
          const r = await compactThread(selected.id, mode);
          const fresh = await getThread(selected.id);
          const keep = residentKeepIds();
          setThreads((prev) => landThreadFull(prev, fresh, { keep }));
          setBackendText(`已压缩：${r.mode} ${r.before} → ${r.after} 条`);
          return true;
        } catch (e) {
          log.warn("app.compact_failed", "compact 失败 thread=" + selected.id + " mode=" + (mode ?? "snapshot"), e);
          setBackendText(`compact 失败：${toErrorMessage(e)}`);
          return false;
        }
      }
      if (!selected) return false;
      const isSteer = selected.status === "running";
      setSending(true);
      setBackendText("running…");
      // 先清掉上轮残留增量，turn_started 会再建空增量。
      setLiveMap((prev) => {
        if (!(selected.id in prev)) return prev;
        const next = { ...prev };
        delete next[selected.id];
        return next;
      });
      try {
        if (isSteer) {
          await steerThread(selected.id, blocks);
        } else {
          await promptThread(selected.id, blocks);
        }
        const fresh = await getThread(selected.id);
        const keep = residentKeepIds();
        setThreads((prev) => landThreadFull(prev, fresh, { keep }));
        return true;
      } catch (e) {
        log.warn("app.prompt_failed", (isSteer ? "steer" : "prompt") + " 失败 thread=" + selected.id, e);
        const msg = toErrorMessage(e);
        setBackendText(`${isSteer ? "steer" : "prompt"} 失败：${msg}`);
        return false;
      } finally {
        setSending(false);
      }
    },
    [selected, sending, stopping, setLiveMap, activeBranch, handleCreate, residentKeepIds],
  );

  // 终端选中 -> Thread：插入 = 进该 Thread 的编辑器草稿并切过去，留空给用户加指令；
  // 走 insertIntoThread 统一通道：TailInput 已挂载（右侧面板插入时）只 dispatch 进编辑器、由其 onUpdate 落盘，
  // 未挂载（终端 Tab 下流区已卸载）回落 store + 落盘、切过去重挂载时从 store 装回——两路互斥才不会重复追加。
  // 直接发送走同一 handleSend（空闲 prompt、跑中 steer），正忙发不出去时回落到插入，选中文本绝不丢。
  const handleInsertTerminalText = useCallback(
    (raw: string) => {
      if (!selectedThreadId) return;
      const message = terminalMessageText(raw);
      if (message === "") return;
      insertIntoThread(selectedThreadId, message);
      setTabsByThread((prev) => activateTab(prev, selectedThreadId, "thread"));
    },
    [selectedThreadId],
  );
  const handleSendTerminalText = useCallback(
    async (raw: string) => {
      const message = terminalMessageText(raw);
      if (message === "") return;
      const ok = await handleSend([{ kind: "text", text: message }]);
      if (!ok) handleInsertTerminalText(raw);
    },
    [handleSend, handleInsertTerminalText],
  );

  // 底栏停止：只停选中 Thread/SubThread（后端主 ID 连带子 cancelDFS，子只自身）。
  // 跑中删保护不受影响（DELETE 仍 409）。
  const handleStop = useCallback(async () => {
    if (!selected || selected.status !== "running" || stopping) return;
    setStopping(true);
    try {
      await interruptThread(selected.id);
    } catch (e) {
      log.warn("app.stop_failed", "停止失败 thread=" + selected.id, e);
      setBackendText(`停止失败：${toErrorMessage(e)}`);
    } finally {
      setStopping(false);
    }
  }, [selected, stopping]);

  // 传给 Sidebar（memo）/StatusBar 的稳定回调：live delta 每帧重渲 App 时，
  // inline 箭头会让 memo 形同虚设。以下为 void 适配层（原 handler 均为 async，
  // Sidebar/StatusBar 只需要同步签名），依赖按所包 handler 的实取依赖传递，
  // 不改变原 handler 闭包口径与行为；开关类走函数式更新故空依赖恒稳。
  const handleSidebarToggleBranch = useCallback((id: string) => { void handleToggleBranch(id); }, [handleToggleBranch]);
  const handleSidebarToggle = useCallback(() => setSidebarOpen((v) => !v), []);
  const handleSidebarResize = useCallback((w: number) => { setSidebarWidth(clampSidebarWidth(w)); }, []);
  const handleToggleRightPanel = useCallback(() => {
    if (!selectedThreadId) return;
    const willOpen = !rightPanelOpen;
    setTabsByThread((prev) => setThreadPanelOpen(prev, selectedThreadId, willOpen));
    if (!willOpen) restoreFocusAfterPanelClose();
  }, [selectedThreadId, rightPanelOpen, restoreFocusAfterPanelClose]);
  const handleCloseRightPanel = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => setThreadPanelOpen(prev, selectedThreadId, false));
    restoreFocusAfterPanelClose();
  }, [selectedThreadId, restoreFocusAfterPanelClose]);
  const handleRightPanelResize = useCallback((w: number) => { setRightPanelWidth(clampRightPanelWidth(w)); }, []);
  const handleSidebarCreateThread = useCallback((bid: string) => { void handleCreate(bid); }, [handleCreate]);
  const handleSidebarCreateBranch = useCallback(() => { void handlePickAndCreateBranch(); }, [handlePickAndCreateBranch]);
  const handleSidebarDelete = useCallback((id: string) => { void handleDelete(id); }, [handleDelete]);
  const handleSidebarDeleteBranch = useCallback((id: string) => { void handleDeleteBranch(id); }, [handleDeleteBranch]);
  const handleSidebarArchive = useCallback((id: string, archived: boolean) => { void handleArchive(id, archived); }, [handleArchive]);
  // 新建聚焦消费：TailInput 聚焦一次即清，免得切走再回来又抢焦点。
  const handleFocusConsumed = useCallback(() => setPendingFocusThreadId(null), []);
  // StatusBar 当前非 memo，也一并稳定引用：避免日后包 memo 时再被 inline 击穿。
  const handleStatusBarChange = useCallback((next: StatusInfo) => { void handleStatusChange(next); }, [handleStatusChange]);
  // 侧栏齿轮入口：选中 SubThread 时底栏两下拉全灰，直落「子线程默认」页才够得着唯一能改它的地方。
  const handleStatusBarOpenSettings = useCallback(() => {
    setSettingsInitialTab(isSubSelected ? "subthreads" : undefined);
    setSettingsOpen(true);
  }, [isSubSelected]);
  const handleStatusBarStop = useCallback(() => { void handleStop(); }, [handleStop]);

  const live = selectedThreadId ? (liveMap[selectedThreadId] ?? EMPTY_LIVE_BUF) : EMPTY_LIVE_BUF;
  // 主视图分支：默认只 Thread；没有动态 Tab 时不渲染改动/终端任何内容区。
  const showDiff = activeTab === "diff" && branches.length > 0;
  const showThread = activeTab === "thread";
  // 手动路径回落表单：空态在「+ 新建 Branch」钮原位展开（见 branches.length===0 分支）；
  // 已有 Branch 时同一表单在主区上方展开（侧栏新建入口触发、无空态时也够得着）。
  const manualBranchForm = manualBranchOpen ? (
    <ManualBranchForm
      path={manualBranchPath}
      submitting={manualBranchSubmitting}
      error={manualBranchError}
      onPathChange={setManualBranchPath}
      onSubmitPath={handleCreateBranchManual}
      onSubmitTemp={handleCreateTempBranch}
      onCancel={handleCancelManualBranch}
    />
  ) : null;

  return (
    <div
      className={`${sidebarOpen ? "app" : "app collapsed"}${showRightPanel ? " panel-open" : ""}`}
      style={
        {
          "--tree-sidebar-width": `${sidebarWidth}px`,
          "--tree-panel-width": `${rightPanelWidth}px`,
        } as CSSProperties
      }
    >
      <Sidebar
        branches={branches}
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
        sidebarWidth={sidebarWidth}
        onResizeSidebar={handleSidebarResize}
        onSelectThread={handleSelectThread}
        onCreateThread={handleSidebarCreateThread}
        onCreateBranch={handleSidebarCreateBranch}
        creatingBranch={branchPicking}
        onDelete={handleSidebarDelete}
        onDeleteBranch={handleSidebarDeleteBranch}
        onArchive={handleSidebarArchive}
        archivedThreads={archivedThreads}
      />
      {sidebarOpen && (
        <button
          type="button"
          className="sidebar-scrim"
          aria-label="关闭 Thread 列表"
          onClick={handleSidebarToggle}
        />
      )}
      <main className="main">
        <div className="mobile-topbar">
          <button type="button" className="mobile-nav-btn" onClick={handleSidebarToggle}>
            <Icon name="panel-left" /> Thread
          </button>
          <span className="mobile-topbar-title">{selected?.title || "tree"}</span>
          {/* ≤768px 底栏 .status-right 整段隐藏，顶栏补紧凑模型下拉（组件在 AppChrome） */}
          <MobileModelSelect providers={providers} status={status} isSubSelected={isSubSelected} onStatusChange={handleStatusChange} />
        </div>
        {branches.length > 0 && (
          <MainTabs
            tabs={tabs}
            git={gitStatus}
            onActivate={handleActivateTab}
            onClose={handleCloseTab}
            onAddTerminal={handleAddTerminal}
            canAddTerminal={selectedThreadId !== ""}
            rightPanelOpen={rightPanelOpen}
            onToggleRightPanel={handleToggleRightPanel}
            canToggleRightPanel={selectedThreadId !== ""}
          />
        )}
        {branches.length > 0 && manualBranchForm}
        {/* 按 threadId 为键整块重挂：切换时走 thread-enter 淡入（见 styles.css），遮终端 snapshot 回放延迟的闪动 */}
        <div className="thread-switch" key={selectedThreadId || "none"}>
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
            <div className="scroll">
              <div className="stream-empty">先选一个 Thread，再看它的 Git 改动</div>
            </div>
          ))}
        {showThread && (
          <div className={selected?.status === "running" ? "scroll streaming" : "scroll"} ref={scrollRef}>
            {startupState === "loading" || startupState === "failed" || branches.length === 0 ? (
              <ThreadMainEmpty
                kind={startupState === "loading" ? "loading" : startupState === "failed" ? "failed" : "empty"}
                branchPicking={branchPicking}
                onCreateBranch={() => void handlePickAndCreateBranch()}
                manualForm={manualBranchForm}
              />
            ) : (
              <BlockStream
                thread={selected}
                parentThread={parentThread}
                subSummary={subSummary}
                childSubThreads={childrenThreads}
                switching={switchingThreadId !== "" && switchingThreadId === selectedThreadId}
                onOpenThread={handleSelectThread}
                onSend={handleSend}
                sending={sending}
                live={live}
                autoFocusThread={pendingFocusThreadId !== null && pendingFocusThreadId === selectedThreadId}
                onAutoFocused={handleFocusConsumed}
                onFork={handleFork}
              />
            )}
          </div>
        )}
        {/* 多终端 Tab 各是独立常驻 shell（实例键 tab:terminal:N）；非激活项只隐藏（active=false）保活连接与历史，切 Thread才整体卸载。 */}
        {branches.length > 0 && selectedThreadId !== "" && (
          <TerminalAreas threadId={selectedThreadId} terminals={tabs.terminals} activeTerminal={activeTerminal} onInsert={handleInsertTerminalText} onSend={handleSendTerminalText} />
        )}
        </div>
      </main>
      {panelMount && (
        <RightPanelMount tid={panelMount.tid} width={rightPanelWidth} panelOpen={showRightPanel} onResize={handleRightPanelResize} onClose={handleCloseRightPanel} onInsert={handleInsertTerminalText} onSend={handleSendTerminalText} />
      )}
      <StatusBar status={status} usage={selected?.usage ?? null} context={ctxInfo} git={gitStatus} workdir={selected?.workspaces?.[0]?.Path ?? ""} onChange={handleStatusBarChange} providers={providers} disabled={isSubSelected} isSubThread={isSubSelected} disabledHint="SubThread 模型请在设置的「子线程默认」配，底栏只改 Thread" canStop={selected?.status === "running"} stopping={stopping} onStop={handleStatusBarStop} gitBusy={gitBusy} gitAction={gitAction} onGitAction={handleGitAction} onOpenDiff={handleOpenDiff} inflight={inflight} />
      {settingsOpen && (
        <SettingsDialog
          online={online}
          providers={providers}
          onProvidersChange={setProviders}
          initialTab={settingsInitialTab}
          currentSelection={{ provider: status.provider, model: status.model }}
          switchDisabledReason={isSubSelected ? "当前选中的是子线程，请在「子线程默认」配" : undefined}
          onSwitchModel={handleSettingsSwitchModel}
          closeGuardRef={settingsCloseGuardRef}
          onClose={handleSettingsClose}
          onRequestClose={() => { if (settingsCloseGuardRef.current?.requestClose() === false) return; handleSettingsClose(); }}
        />
      )}
      <ToastHost />
    </div>
  );
}
