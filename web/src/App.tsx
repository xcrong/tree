import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState, type ChangeEvent, type CSSProperties } from "react";
import Sidebar, { clampSidebarWidth } from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import MainTabs from "./components/MainTabs";
import { persistThreadDraft, tailDrafts, terminalMessageText } from "./components/tailDrafts";
import StatusBar from "./components/StatusBar";
import type { Branch, DefaultsInfo, ProviderInfo, StatusInfo, Thread } from "./types";
import {
  archiveThread,
  compactThread,
  createBranch,
  createThread,
  deleteBranch,
  deleteThread,
  setThreadProvider,
  getThread,
  getDefaults,
  interruptThread,
  pickNativeDir,
  promptThread,
  steerThread,
  switchProvider,
  toErrorMessage,
  type PromptBlock,
} from "./api/client";
import { applyResidentLimit, collectSubtreeIds, displayOrder, loadBranchFullThreads, neighborAfterDelete, partitionArchived, replaceThread, stripThread, upsertThread } from "./api/threads";
import { log } from "./log";
import ToastHost from "./components/Toast";
import Dialog from "./components/Dialog";
import { Icon } from "./components/icons";
import { showToast } from "./utils/toast";
import type { SettingsCloseGuard, SettingsTab } from "./components/Settings";
import { useLiveFeed } from "./hooks/useLiveFeed";
import { threadIdFromHash, useAppPersistence } from "./hooks/useAppPersistence";
import { buildCombos, comboValue, parseCombo } from "./utils/providerCombos";
import { useAppStartup } from "./hooks/useAppStartup";
import { useGitContextPolling } from "./hooks/useGitContextPolling";
import { usePanelFocus } from "./hooks/usePanelFocus";
import { useRightPanelMount, useWideScreen } from "./hooks/useRightPanelMount";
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
  loadStored,
  loadStoredList,
} from "./utils/appStorage";
import {
  activateTab,
  addTerminal,
  closeTab,
  loadTabsByThread,
  openDiff,
  resolveThreadTabs,
  setThreadPanelOpen,
  withoutThreadTabs,
  type TabId,
  type ThreadTabs,
} from "./utils/mainView";

// 重组件懒加载：设置/终端（xterm）/改动/右侧面板拆出首屏包，首次打开才拉 chunk；
// 挂载语义不变——已挂载实例的显隐/卸载仍由各处原渲染条件管，Suspense 只在首次挂载 suspend 时出 fallback。
const Settings = lazy(() => import("./components/Settings"));
const TerminalView = lazy(() => import("./components/TerminalView"));
const GitDiffView = lazy(() => import("./components/GitDiffView"));
const RightTerminalPanel = lazy(() => import("./components/RightTerminalPanel"));
// clamp 不随面板静态导入：静态 import 同模块会把面板（及传递的 xterm）留在首屏包，懒加载失效。
// 数字与 RightTerminalPanel 的 DEFAULT/MIN/MAX（440/320/640）同口径，面板文件仍是该组常量唯一出处。
function clampRightPanelWidth(w: number): number {
  if (!Number.isFinite(w) || w <= 0) return 440;
  return Math.min(640, Math.max(320, Math.round(w)));
}
function LazyFallback() {
  return <div className="stream-empty">加载中…</div>;
}

export default function App() {
  // branches=Branch 列表；threads=已展开多个 Branch的 Thread并集（含 SubThread，用 parentThreadId 区分）。
  const [branches, setBranches] = useState<Branch[]>([]);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [openBranchIds, setOpenBranchIds] = useState<string[]>(() => loadStoredList(OPEN_BRANCHES_KEY));
  const [sidebarOpen, setSidebarOpen] = useState(() => {
    // 手机上侧栏是抽屉：默认关并唤出，不沿用桌面展开偏好（回桌面再恢复）。
    if (window.matchMedia("(max-width: 768px)").matches) return false;
    return loadStored(SIDEBAR_KEY) !== "0";
  });
  // 侧栏展开宽度：拖拽改宽即写，收起态不参与 grid（collapsed 恒 48px）。
  const [sidebarWidth, setSidebarWidth] = useState(() => clampSidebarWidth(Number(loadStored(SIDEBAR_WIDTH_KEY))));
  // 右侧终端面板开合按 Thread 存（tabs.panelOpen，与终端 Tab 同一隔离口径）；宽度是看屏习惯，全局落盘。
  const [rightPanelWidth, setRightPanelWidth] = useState(() => clampRightPanelWidth(Number(loadStored(RIGHT_PANEL_WIDTH_KEY))));
  // 各 Thread的 Tab 记忆（列表 + 选中项）：切选中即恢复该 Thread的一套，改 Tab 只写当前 Thread一项。
  const [tabsByThread, setTabsByThread] = useState<Record<string, ThreadTabs>>(() => loadTabsByThread());
  // 选中初值：落地 hash 优先于 localStorage（分享链接直达）；useAppStartup 启动恢复只认
  // localStorage、会在摘要到达后覆写此处初值，故 ready 后须按当前 hash 纠正一次（见下方恢复 effect）。
  const [selectedThreadId, setSelectedThreadId] = useState(
    () => threadIdFromHash(window.location.hash) || loadStored(SEL_THREAD_KEY),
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
  const handleActivateTab = useCallback(
    (id: TabId) => {
      if (!selectedThreadId) return;
      setTabsByThread((prev) => activateTab(prev, selectedThreadId, id));
    },
    [selectedThreadId],
  );
  // 底栏 git 状态点进来：改动单例，已存在只聚焦；× 关掉后可再点重建。
  const handleOpenDiff = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => openDiff(prev, selectedThreadId));
  }, [selectedThreadId]);
  const handleAddTerminal = useCallback(() => {
    if (!selectedThreadId) return;
    setTabsByThread((prev) => addTerminal(prev, selectedThreadId));
  }, [selectedThreadId]);
  const handleCloseTab = useCallback(
    (id: TabId) => {
      if (!selectedThreadId) return;
      setTabsByThread((prev) => closeTab(prev, selectedThreadId, id));
    },
    [selectedThreadId],
  );
  // 已拉过摘要的Branch（区分"空 Branch"与"未加载"，避免重复拉摘要）。
  const loadedRef = useRef<Set<string>>(new Set());
  // 切 Thread 补拉飞行态：getThread 在途的目标 tid（""=不在拉），底部加载动画据此显隐；
  // seq 闸防快速连切时旧请求回来把新请求的指示提前熄掉。
  const [switchingThreadId, setSwitchingThreadId] = useState("");
  const switchingSeqRef = useRef(0);
  // messages 驻留 LRU：MRU 在前、上限 3；threads 长期只存摘要，选中+最近 3 个才常驻全量。
  const recentRef = useRef<string[]>([]);
  // 选中补拉在飞集合：同一 id 已在飞时 effect 重跑不再双发（不同 id 可并行，seq 只管指示灯）。
  const inFlightRef = useRef<Set<string>>(new Set());
  // 最新快照镜像：异步回调里同步读，不靠闭包旧值（与 useLiveFeed 的 threadsRef 同口径）。
  // ref 只在 commit 后同步（render 期写 ref 会被 react/refs 拦）；选中补拉 effect 在下面声明，
  // 本同步跑在它之前，同轮 effect 读到的就是最新快照。
  const threadsRef = useRef(threads);
  const selectedRef = useRef(selectedThreadId);
  useEffect(() => {
    threadsRef.current = threads;
  }, [threads]);
  useEffect(() => {
    selectedRef.current = selectedThreadId;
  }, [selectedThreadId]);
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
  // 原生目录框不可用（后端 501 等）时的手动路径回落：pick 失败才展开，提交失败原文显示在框下。
  const [manualBranchOpen, setManualBranchOpen] = useState(false);
  const [manualBranchPath, setManualBranchPath] = useState("");
  const [manualBranchError, setManualBranchError] = useState("");
  const [manualBranchSubmitting, setManualBranchSubmitting] = useState<"path" | "temp" | null>(null);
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

  // 流式增量 + SSE 订阅收敛到 useLiveFeed（rAF 节流聚合 delta，终态清增量并拉全量兜底）。
  // branch.deleted 跨端同步由 useLiveFeed 摘 Branch + 摘其下 Thread（各 Thread thread.deleted 先行）。
  const { liveMap, setLiveMap } = useLiveFeed({
    online,
    threads,
    setThreads,
    setSelectedThreadId,
    setBackendText,
    setBranches,
    setOpenBranchIds,
    onThreadGone: removeThreadTabs,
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
        touchRecent(selectedThreadId);
        setThreads((prev) => applyResidentLimit(replaceThread(prev, full), residentKeepIds()));
        if (full.status !== "running") clearLiveFor(selectedThreadId);
        settle();
      })
      .catch((err) => {
        inFlightRef.current.delete(selectedThreadId);
        settle();
        log.warn("app.select_refetch_failed", `选中补拉全量失败，保留摘要态 id=${selectedThreadId}（下次切入再试）`, err);
      });
  }, [selectedThreadId, threads.length, touchRecent, residentKeepIds, clearLiveFor]);

  // 阅读位置记忆：ref 指 .scroll（唯一纵向滚动容器），按Thread 恢复刷新前的阅读位置；
  // 只在 Thread Tab 在场时接线——切去终端/改动 Tab 时 .scroll 卸载，切回须重跑恢复（见 scrollSlot）。
  const scrollRef = useRef<HTMLDivElement | null>(null);
  useScrollMemory(scrollRef, selectedThreadId, activeTab === "thread");

  const { gitStatus, ctxInfo, gitBusy, gitNotice, handleGitAction } = useGitContextPolling({
    online,
    selectedThreadId,
  });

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
  // 选中 Thread 的直属子任务汇总：从 threads 并集按 parentThreadId===selected 算（BlockStream 只在合计>0 时渲染）。
  const subSummary = useMemo(() => {
    if (!selectedThreadId) return null;
    let running = 0;
    let failed = 0;
    for (const t of threads) {
      if (t.parentThreadId !== selectedThreadId) continue;
      if (t.status === "running") running += 1;
      else if (t.status === "failed") failed += 1;
    }
    return { running, failed };
  }, [threads, selectedThreadId]);

  const isSubSelected = !!selected?.parentThreadId;
  // 底栏选择直派生（无派生 effect、无乐观双写）：Thread 显式优先（无则回落运行时 current）；
  // SubThread 工种值优先，否则父主模型（回落父级口径不变），再否则回落 current；思考强度取选中 DTO。
  // backend 瞬时文案走独立 backendText 状态，与三字段不再混写。
  const derivedSelection = useMemo(() => {
    const effort = selected?.thinkingEffort ?? "";
    const current = providers.find((p) => p.current) ?? providers[0];
    const currentSel = current
      ? { provider: current.id, model: current.model ?? "", thinkingEffort: effort }
      : { provider: "", model: "", thinkingEffort: effort };
    if (!selected) return currentSel;
    if (selected.parentThreadId) {
      const kd = defaults?.kinds?.[selected.kind ?? "worker"];
      if (kd?.provider) return { provider: kd.provider, model: kd.model ?? "", thinkingEffort: effort };
      const parent = threads.find((x) => x.id === selected.parentThreadId);
      if (parent?.providerId) return { provider: parent.providerId, model: parent.model ?? "", thinkingEffort: effort };
      return currentSel;
    }
    if (selected.providerId) {
      return { provider: selected.providerId, model: selected.model ?? "", thinkingEffort: effort };
    }
    return currentSel;
  }, [selected, providers, defaults, threads]);
  const status: StatusInfo = useMemo(
    () => ({ ...derivedSelection, backend: backendText }),
    [derivedSelection, backendText],
  );
  // 移动端顶栏模型下拉的组合（与底栏 StatusBar 同源同口径：buildCombos 带回显兜底，
  // comboValue 取当前值，命不中现拼 value）；只放模型主下拉，思考强度仍只在桌面底栏。
  const mobileCombos = useMemo(
    () => buildCombos(providers, { providerId: status.provider, model: status.model }),
    [providers, status.provider, status.model],
  );
  const mobileComboValue = useMemo(
    () => comboValue(mobileCombos, status.provider, status.model ?? ""),
    [mobileCombos, status.provider, status.model],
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
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    setOpenBranchIds((prev) => (prev.includes(id) ? prev : [...prev, id]));
    if (loadedRef.current.has(id)) return;
    const target = branches.find((b) => b.id === id);
    // loadBranchFullThreads 已改走摘要接口，返回 [] 即该 Branch暂无 Thread；拉取失败回滚展开态以便重试。
    let summaries: Thread[];
    try {
      summaries = await loadBranchFullThreads(target);
    } catch (e) {
      log.warn("app.expand_branch_failed", `展开 Branch 拉摘要失败 branch=${id}`, e);
      setOpenBranchIds((prev) => prev.filter((x) => x !== id));
      return;
    }
    loadedRef.current.add(id);
    setThreads((prev) => [...prev.filter((t) => t.branchId !== id), ...summaries]);
  }, [branches, openBranchIds]);

  // 新建 Branch 成功落点（原生框与手动回落共用）：追加进列表、展开、标记已加载。
  const adoptCreatedBranch = useCallback((nb: Branch) => {
    setBranches((prev) => [...prev, nb]);
    setOpenBranchIds((prev) => (prev.includes(nb.id) ? prev : [...prev, nb.id]));
    loadedRef.current.add(nb.id);
  }, []);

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

  // 手动回落建 Branch：path 给绝对路径走绑定目录；null 走临时 Branch（后端 POST /api/branches 支持空 path）。
  // 失败把后端 {error} 原文（toErrorMessage 取 message）留在框下，不走底栏，避免被瞬时文案冲掉。
  const submitManualBranch = useCallback(
    async (path: string | null, kind: "path" | "temp"): Promise<Branch | null> => {
      if (manualBranchSubmitting) return null;
      setManualBranchSubmitting(kind);
      setManualBranchError("");
      try {
        const nb = path === null ? await createBranch({}) : await createBranch({ path });
        adoptCreatedBranch(nb);
        setManualBranchOpen(false);
        setManualBranchPath("");
        setBackendText("connected（/api）");
        return nb;
      } catch (e) {
        log.warn("app.create_branch_manual_failed", "手动路径新建 Branch 失败", e);
        setManualBranchError(toErrorMessage(e));
        return null;
      } finally {
        setManualBranchSubmitting(null);
      }
    },
    [adoptCreatedBranch, manualBranchSubmitting],
  );
  const handleCreateBranchManual = useCallback(() => {
    void submitManualBranch(manualBranchPath.trim(), "path");
  }, [submitManualBranch, manualBranchPath]);
  const handleCreateTempBranch = useCallback(() => {
    void submitManualBranch(null, "temp");
  }, [submitManualBranch]);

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
      setBranches((prev) => prev.map((b) => (b.id === bid ? { ...b, threadIds: [...b.threadIds, nt.id] } : b)));
      // 多个 Branch 并集：建 Branch展开（防收起看不见），新 Thread 直接并入，主视图切过去。
      setOpenBranchIds((prev) => (prev.includes(bid) ? prev : [...prev, bid]));
      loadedRef.current.add(bid);
      touchRecent(nt.id);
      setThreads((prev) => applyResidentLimit(upsertThread(prev, nt), residentKeepIds()));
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

  // 删除已是 Sidebar 行内两步确认（arm →“确认删除？”再点才到这里），此处直接执行；
  // 级联语义：DELETE Thread 删整棵子树（SubThread 一并删），本地同步摘除整棵子树，SSE thread.deleted 兜底。
  const handleDelete = useCallback(
    async (id: string) => {
      try {
        await deleteThread(id);
      } catch (e) {
        log.warn("app.delete_thread_failed", `删除 Thread 失败 id=${id}`, e);
        showToast(`删除失败：${toErrorMessage(e)}`, "error");
        return;
      }
      const drop = collectSubtreeIds(threads, id);
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      const next = threads.filter((t) => !drop.has(t.id));
      removeThreadTabs(drop);
      setThreads(next);
      if (drop.has(selectedThreadId)) {
        // 焦点落到展示序里紧挨着上面的存活项（删首个则取下面），不再跳首个。
        // 归档区删除选中归档项：该项不在活跃序内 neighbor 为空，回落活跃序首项。
        const order = displayOrder(branches, threads);
        setSelectedThreadId(neighborAfterDelete(order, drop, id) || order[0]?.id || "");
      }
    },
    [threads, selectedThreadId, branches, removeThreadTabs],
  );

  // 删 Branch 已是 Sidebar 行内两步确认，此处直接执行；
  // 级联语义：DELETE Branch 删 Branch 下整棵子树，本地同步摘 Branch + 摘其下 Thread，SSE branch.deleted 兜底跨端。
  const handleDeleteBranch = useCallback(
    async (branchId: string) => {
      const target = branches.find((b) => b.id === branchId);
      if (!target) return;
      try {
        await deleteBranch(branchId);
      } catch (e) {
        log.warn("app.delete_branch_failed", "删除 Branch 失败 branch=" + branchId, e);
        setBackendText(`删除 Branch 失败：${toErrorMessage(e)}`);
        return;
      }
      const drop = new Set(threads.filter((t) => t.branchId === branchId).map((t) => t.id));
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      const nextBranches = branches.filter((b) => b.id !== branchId);
      const nextThreads = threads.filter((t) => t.branchId !== branchId);
      setBranches(nextBranches);
      setThreads(nextThreads);
      setOpenBranchIds((prev) => prev.filter((id) => id !== branchId));
      loadedRef.current.delete(branchId);
      removeThreadTabs(drop);
      // 选中落到被删 Branch时切到展示序首个存活项，无存活即清空。
      if (drop.has(selectedThreadId)) {
        const order = displayOrder(nextBranches, nextThreads);
        setSelectedThreadId(order[0]?.id ?? "");
      }
      setBackendText("connected（/api）");
    },
    [branches, threads, selectedThreadId, removeThreadTabs],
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
          subtree.has(t.id) ? { ...t, status: archived ? ("archived" as const) : ("pending" as const) } : t,
        );
      });
      getThread(id)
        .then((full) =>
          setThreads((prev) => {
            const resident =
              prev.find((t) => t.id === id)?.messages !== undefined ||
              recentRef.current.includes(id) ||
              selectedRef.current === id;
            return replaceThread(prev, resident ? full : stripThread(full));
          }),
        )
        .catch((e) => log.warn("app.archive_refetch_failed", `归档后补拉失败 id=${id}`, e));
      if (archived && selectedThreadId === id) {
        // 归档后该 Thread 从展示序消失：与 handleDelete 同口径，焦点落到展示序里紧挨着上面的存活项（无上面则取下面）。
        const order = displayOrder(branches, threads);
        setSelectedThreadId(neighborAfterDelete(order, new Set([id]), id));
      }
    },
    [branches, threads, selectedThreadId],
  );

  // 状态栏=主模型（只改 Thread 显式）：子选中禁用。
  // 主：PUT /provider 改显式为唯一来源；POST /current 仅同步运行时快照做展示与老空主迁移兜底，不参与新主解析。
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
          setThreads((prev) => replaceThread(prev, updated));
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
            setThreads((prev) => replaceThread(prev, updated));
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
    [online, status, selected, selectedThreadId],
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
  // 移动端顶栏模型下拉：与底栏同一落字通道（handleStatusChange）；思考强度沿用 status 现值透传。
  const handleMobileModelChange = useCallback(
    (e: ChangeEvent<HTMLSelectElement>) => {
      const raw = e.target.value;
      if (!raw) return;
      const { provider: providerId, model } = parseCombo(raw);
      handleStatusChange({ ...status, provider: providerId, model });
    },
    [handleStatusChange, status],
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
      // /compact[ soft]：soft 才传 mode，其余默认快照硬切；成功后拉全量刷新，失败展示后端文案。
      if (RE_BUILTIN_COMPACT.test(first) && selected) {
        const arg = first.slice("/compact".length).trim().toLowerCase();
        const mode = arg === "soft" ? "soft" : undefined;
        setBackendText("compact 中…");
        try {
          const r = await compactThread(selected.id, mode);
          const fresh = await getThread(selected.id);
          setThreads((prev) => replaceThread(prev, fresh));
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
        setThreads((prev) => replaceThread(prev, fresh));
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
    [selected, sending, stopping, setLiveMap, activeBranch, handleCreate],
  );

  // 终端选中 -> Thread：插入 = 进该 Thread 的编辑器草稿（内存+后端各存一份）并切过去，留空给用户加指令；
  // 直接发送走同一 handleSend（空闲 prompt、跑中 steer），正忙发不出去时回落到插入，选中文本绝不丢。
  const handleInsertTerminalText = useCallback(
    (raw: string) => {
      if (!selectedThreadId) return;
      const message = terminalMessageText(raw);
      if (message === "") return;
      const doc = tailDrafts.appendText(selectedThreadId, message);
      void persistThreadDraft(selectedThreadId, doc);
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
  const handleStatusBarOpenSettings = useCallback(() => {
    setSettingsInitialTab(undefined);
    setSettingsOpen(true);
  }, []);
  // 子线程底栏两下拉禁用时的直达入口：打开设置并定位「子线程默认」页（initialTab 契约）。
  const handleOpenSubthreadSettings = useCallback(() => {
    setSettingsInitialTab("subthreads");
    setSettingsOpen(true);
  }, []);
  const handleStatusBarStop = useCallback(() => { void handleStop(); }, [handleStop]);

  const live = selectedThreadId ? (liveMap[selectedThreadId] ?? EMPTY_LIVE_BUF) : EMPTY_LIVE_BUF;
  // 转向口径与 handleSend 内 isSteer 同源：当前选中 Thread running 才走 steer、底栏钮才转「转向发送」。
  const isSteer = selected?.status === "running";
  // 主视图分支：默认只 Thread；没有动态 Tab 时不渲染改动/终端任何内容区。
  const showDiff = activeTab === "diff" && branches.length > 0;
  const showThread = activeTab === "thread";
  // 手动路径回落表单：空态在「+ 新建 Branch」钮原位展开（见 branches.length===0 分支）；
  // 已有 Branch 时同一表单在主区上方展开（侧栏新建入口触发、无空态时也够得着）。
  const manualBranchForm = manualBranchOpen ? (
    <form
      className="manual-branch-fallback"
      onSubmit={(e) => {
        e.preventDefault();
        handleCreateBranchManual();
      }}
    >
      <label className="manual-branch-label">
        Branch 目录（绝对路径）
        <input
          type="text"
          className="manual-branch-input"
          value={manualBranchPath}
          onChange={(e) => setManualBranchPath(e.target.value)}
          placeholder="/absolute/path/to/repo"
          disabled={manualBranchSubmitting !== null}
        />
      </label>
      <div className="set-row">
        <button
          type="submit"
          className="btn-primary"
          disabled={manualBranchSubmitting !== null || manualBranchPath.trim() === ""}
        >
          {manualBranchSubmitting === "path" ? "建 Branch 中…" : "确认建 Branch"}
        </button>
        <button type="button" onClick={handleCreateTempBranch} disabled={manualBranchSubmitting !== null}>
          {manualBranchSubmitting === "temp" ? "建 Branch 中…" : "建临时 Branch（无目录）"}
        </button>
        <button
          type="button"
          onClick={() => {
            setManualBranchOpen(false);
            setManualBranchError("");
          }}
          disabled={manualBranchSubmitting !== null}
        >
          取消
        </button>
      </div>
      {manualBranchError && (
        <div className="manual-branch-error" role="alert">
          {manualBranchError}
        </div>
      )}
    </form>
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
          {/* ≤768px 底栏 .status-right 整段隐藏，故顶栏标题旁补紧凑模型下拉（仅模型主项）；
              本容器桌面 display:none，className=mobile-model-select 留给 styles 包补尺寸规则，
              可见性不依赖该规则、也不依赖改 .status-right 的隐藏规则。禁用口径与底栏一致：
              无供应商（!live）或 SubThread 选中时禁用，直达行仍是下方 .sub-disabled-hint。 */}
          <select
            className="mobile-model-select"
            value={mobileComboValue}
            onChange={handleMobileModelChange}
            disabled={providers.length === 0 || isSubSelected}
            aria-label="供应商 / 模型"
            title={isSubSelected ? "SubThread 模型请在设置的「子线程默认」配，底栏只改 Thread" : "供应商 / 模型（主模型，SubThread 在设置的「子线程默认」配）"}
          >
            {(providers.length === 0 || mobileComboValue === "") && (
              <option key="" value="">
                —
              </option>
            )}
            {mobileCombos.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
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
        {showDiff && (
          <div className="scroll">
            {selectedThreadId ? (
              <Suspense fallback={<LazyFallback />}>
                <GitDiffView key={selectedThreadId} threadId={selectedThreadId} />
              </Suspense>
            ) : (
              <div className="stream-empty">先选一个 Thread，再看它的工作区改动</div>
            )}
          </div>
        )}
        {showThread && (
          <div className={selected?.status === "running" ? "scroll streaming" : "scroll"} ref={scrollRef}>
            {startupState === "loading" ? (
              <div className="stream-empty">加载中…</div>
            ) : startupState === "failed" ? (
              <div className="stream-empty">后端不可达，检查服务是否启动</div>
            ) : branches.length === 0 ? (
              <div className="stream-empty">
                暂无 Branch，先新建 Branch 再建 Thread
                <div className="set-row" style={{ marginTop: 8 }}>
                  <button
                    className="btn-primary"
                    onClick={() => void handlePickAndCreateBranch()}
                    disabled={branchPicking}
                  >
                    {branchPicking ? "等待系统选择…" : "+ 新建 Branch"}
                  </button>
                </div>
                {manualBranchForm}
              </div>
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
                isSteer={isSteer}
                live={live}
                autoFocusThread={pendingFocusThreadId !== null && pendingFocusThreadId === selectedThreadId}
                onAutoFocused={handleFocusConsumed}
              />
            )}
          </div>
        )}
        {/* 多终端 Tab 都是当前 Thread同一条常驻 PTY 的 attach（后端一 threadId 一 shell），
            不是多个独立 shell；非激活项只隐藏（active=false）保活连接与历史，切 Thread才整体卸载。 */}
        {branches.length > 0 && selectedThreadId !== "" && tabs.terminals.map((id) => {
          const visible = activeTerminal === id;
          return (
            <div
              key={`${selectedThreadId}:${id}`}
              className={visible ? "terminal-area" : "terminal-area hidden"}
            >
              <Suspense fallback={<LazyFallback />}>
                <TerminalView
                  threadId={selectedThreadId}
                  active={visible}
                  onInsertToThread={handleInsertTerminalText}
                  onSendToThread={handleSendTerminalText}
                />
              </Suspense>
            </div>
          );
          })}
        </div>
      </main>
      {panelMount && (
        <Suspense fallback={<div className="right-panel"><LazyFallback /></div>}>
          <RightTerminalPanel
            key={panelMount.tid}
            threadId={panelMount.tid}
            width={rightPanelWidth}
            panelOpen={showRightPanel}
            onResize={handleRightPanelResize}
            onClose={handleCloseRightPanel}
            onInsertToThread={handleInsertTerminalText}
            onSendToThread={handleSendTerminalText}
          />
        </Suspense>
      )}
      {isSubSelected && (
        <div className="sub-disabled-hint">
          <span>SubThread 模型请在设置的「子线程默认」配，底栏只改 Thread</span>
          <button type="button" className="sub-disabled-hint-btn" onClick={handleOpenSubthreadSettings}>
            打开设置
          </button>
        </div>
      )}
      <StatusBar status={status} usage={selected?.usage ?? null} context={ctxInfo} git={gitStatus} workdir={selected?.workspaces?.[0]?.Path ?? ""} onChange={handleStatusBarChange} providers={providers} disabled={isSubSelected} isSubThread={isSubSelected} disabledHint="SubThread 模型请在设置的「子线程默认」配，底栏只改 Thread" canStop={selected?.status === "running"} stopping={stopping} onStop={handleStatusBarStop} gitBusy={gitBusy} gitNotice={gitNotice} onGitAction={handleGitAction} onOpenDiff={handleOpenDiff} />
      {settingsOpen && (
        <Dialog
          open={settingsOpen}
          label="设置"
          maskClassName="dialog-mask"
          className="dialog settings-dialog"
          onRequestClose={() => { if (settingsCloseGuardRef.current?.requestClose() === false) return; handleSettingsClose(); }}
        >
            <Suspense fallback={<LazyFallback />}>
            <Settings online={online} providers={providers} onProvidersChange={setProviders} initialTab={settingsInitialTab} currentSelection={{ provider: status.provider, model: status.model }} switchDisabledReason={isSubSelected ? "当前选中的是子线程，请在「子线程默认」配" : undefined} onSwitchModel={handleSettingsSwitchModel} closeGuardRef={settingsCloseGuardRef} onClose={handleSettingsClose} />
            </Suspense>
        </Dialog>
      )}
      <ToastHost />
    </div>
  );
}
