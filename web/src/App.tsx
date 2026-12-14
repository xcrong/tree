import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import Sidebar, { clampSidebarWidth } from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import GitDiffView from "./components/GitDiffView";
import MainTabs from "./components/MainTabs";
import Settings from "./components/Settings";
import TerminalView from "./components/TerminalView";
import RightTerminalPanel, { clampRightPanelWidth } from "./components/RightTerminalPanel";
import { toPersistableDoc } from "./components/TailInput";
import { tailDrafts, terminalMessageText } from "./components/tailDrafts";
import StatusBar from "./components/StatusBar";
import type { Branch, ContextInfo, DefaultsInfo, GitStatusInfo, ProviderInfo, StatusInfo, Thread } from "./types";
import {
  archiveThread,
  compactThread,
  createBranch,
  createThread,
  deleteBranch,
  deleteThread,
  setThreadProvider,
  fetchVersion,
  getHealth,
  getGitStatus,
  getThreadContext,
  gitPull,
  gitPush,
  getThread,
  getDefaults,
  interruptThread,
  listBranches,
  listProviders,
  pickNativeDir,
  promptThread,
  saveThreadDraft,
  steerThread,
  switchProvider,
  toErrorMessage,
  type PromptBlock,
} from "./api/client";
import { applyResidentLimit, collectSubtreeIds, displayOrder, loadBranchFullThreads, neighborAfterDelete, replaceThread, stripThread, upsertThread } from "./api/threads";
import { log } from "./log";
import { useLiveFeed } from "./hooks/useLiveFeed";
import { useRightPanelMount, useWideScreen } from "./hooks/useRightPanelMount";
import { usePolling } from "./hooks/usePolling";
import { EMPTY_LIVE_BUF } from "./hooks/liveBuf";
import {
  armCenterCard,
  forgetScroll,
  takeEntryCard,
  useScrollMemory,
} from "./hooks/useScrollMemory";
import {
  OFFLINE_BACKEND,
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
  TABS_BY_THREAD_KEY,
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
  const [selectedThreadId, setSelectedThreadId] = useState(() => loadStored(SEL_THREAD_KEY));
  // 移动端侧栏新建后的输入聚焦：只记刚建出的 thread id，TailInput 聚焦一次即消费清掉；
  // 桌面端不设值，保持原行为；切 Thread回看旧 thread 不会再抢焦点。
  const [pendingFocusThreadId, setPendingFocusThreadId] = useState<string | null>(null);
  // 焦点是否在右侧面板内（focusin 镜像）：切 Thread 提交后旧格已卸载、焦点落 body 时靠它认出「人还在终端里」。
  const panelFocusRef = useRef(false);
  // 指针按下那刻的焦点归属（capture 先于按钮聚焦）：鼠标点侧栏切 Thread 时按钮会先抢焦点，
  // 只看提交后的 activeElement 会漏掉「刚还在面板 xterm 里」这一路。
  const panelPointerRef = useRef<{ inPanel: boolean; at: number }>({ inPanel: false, at: 0 });
  const prevSelectedRef = useRef(selectedThreadId);
  const tabs = resolveThreadTabs(tabsByThread, selectedThreadId);
  const rightPanelOpen = tabs.panelOpen;
  const wideScreen = useWideScreen();
  // 面板目标态（列宽用）；实际挂载由 useRightPanelMount 延迟卸载管。
  const showRightPanel = rightPanelOpen && wideScreen && selectedThreadId !== "" && branches.length > 0;
  const panelMount = useRightPanelMount(showRightPanel, selectedThreadId);
  // 面板焦点镜像：focusin 持续记「焦点是否在面板内」，指针按下 capture 另记按下那刻的归属（见 panelPointerRef）。
  useEffect(() => {
    const onFocusIn = (e: FocusEvent) => {
      panelFocusRef.current = e.target instanceof HTMLElement && e.target.closest(".right-panel") !== null;
    };
    const onPointerDown = () => {
      const ae = document.activeElement;
      panelPointerRef.current = {
        inPanel: ae instanceof HTMLElement && ae.closest(".right-panel") !== null,
        at: Date.now(),
      };
    };
    document.addEventListener("focusin", onFocusIn);
    document.addEventListener("pointerdown", onPointerDown, true);
    return () => {
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("pointerdown", onPointerDown, true);
    };
  }, []);
  // 切 Thread 时人还在面板 xterm 里：新 Thread 视图提交后把焦点送进编辑器（借 pendingFocus 入口，
  // TailInput 聚焦末尾即自清；移动端原逻辑只认新建流且面板在移动端不存在，故桌面限定、不动自动清）。
  useEffect(() => {
    const prev = prevSelectedRef.current;
    prevSelectedRef.current = selectedThreadId;
    if (prev === selectedThreadId || !selectedThreadId) return;
    const ptr = panelPointerRef.current;
    const fromPointer = ptr.inPanel && Date.now() - ptr.at < 2000;
    panelPointerRef.current = { inPanel: false, at: 0 };
    const focusLost = !document.activeElement || document.activeElement === document.body;
    const wasInPanel = fromPointer || (panelFocusRef.current && focusLost);
    panelFocusRef.current = false;
    if (!wasInPanel) return;
    if (window.matchMedia("(max-width: 768px)").matches) return;
    if (resolveThreadTabs(tabsByThread, selectedThreadId).active === "thread") {
      // 下一帧再置位：等新 Thread 视图先提交挂载，TailInput 消费时编辑器必在场，聚焦不落空。
      requestAnimationFrame(() => setPendingFocusThreadId(selectedThreadId));
    } else if (focusLost) {
      // 非 Thread Tab 无编辑器可去：焦点已落 body 时回面板开关钮，焦点在别处（侧栏按钮）则不抢。
      requestAnimationFrame(() => {
        document.querySelector<HTMLElement>('[aria-label="右侧终端面板开关"]')?.focus();
      });
    }
  }, [selectedThreadId, tabsByThread]);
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
  const [showArchived, setShowArchived] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [defaults, setDefaults] = useState<DefaultsInfo | null>(null);
  // backend 瞬时文案独立状态；provider/model/effort 由下方直派生，不再混写同一对象。
  const [backendText, setBackendText] = useState("连接中…");
  const [settingsOpen, setSettingsOpen] = useState(false);
  // 底栏停止按钮飞行态：防重入，SSE thread.interrupted 回来后 useLiveFeed 置 cancelled。
  const [stopping, setStopping] = useState(false);
  // 新建 Branch 等待态：点“新建 Branch”即弹系统框，true 时禁用入口防重入；取消静默收场。
  const [branchPicking, setBranchPicking] = useState(false);
  // 软件更新小红点：启动空闲调一次 fetchVersion（失败静默不打扰），
  // 有更新时在设置齿轮上打点；进设置页再按需 force 刷新（见 UpdateSection）。
  const [hasUpdate, setHasUpdate] = useState(false);
  // 底栏 git 一眼状态：按选中 Thread id 轮询 GET /api/threads/{id}/git（后端 3s 缓存，前端 5s 一轮）。
  // 非仓/离线/未选中置 null 即隐藏该段；失败静默不清旧值，避免底栏闪烁。
  // 离线/未选中时渲染期派生 null（不在 effect 里同步清零，set-state-in-effect）；
  // 选中间切换不查 tid、沿用旧值等新一轮收敛（与原口径一致，tid 只留痕写入来源）。
  const [gitSnap, setGitSnap] = useState<{ tid: string; v: GitStatusInfo | null }>({ tid: "", v: null });
  const gitStatus = online && selectedThreadId ? gitSnap.v : null;
  // 底栏容量树：选中变化即拉一次 + 5s 轮询 GET /api/threads/{id}/context（后端即将提供）。
  // 未就绪/离线/未选中置 null（空心树 + “—”）；失败不清旧值，避免底栏闪烁。
  const [ctxSnap, setCtxSnap] = useState<{ tid: string; v: ContextInfo | null }>({ tid: "", v: null });
  const ctxInfo = online && selectedThreadId ? ctxSnap.v : null;
  // 推拉飞行态：非空时底栏两按钮都禁用，防并发（后端单 workspace 串行）。
  const [gitBusy, setGitBusy] = useState<"push" | "pull" | null>(null);
  const gitBusyRef = useRef<"push" | "pull" | null>(null);
  // 推拉结果短提示：成功/失败文案，5 秒后自动消失（纯展示，不进 backend 文案）。
  const [gitNotice, setGitNotice] = useState<{ ok: boolean; text: string } | null>(null);

  // 展开态持久化：切开合即写 localStorage，刷新恢复（启动时做存在性过滤）。
  useEffect(() => {
    try {
      localStorage.setItem(OPEN_BRANCHES_KEY, JSON.stringify(openBranchIds));
    } catch (e) {
      log.warn("storage.write_failed", "展开态持久化失败，不影响本次展开 key=" + OPEN_BRANCHES_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [openBranchIds]);
  useEffect(() => {
    // 手机抽屉的开关不落盘，避免覆盖桌面侧栏偏好。
    if (window.matchMedia("(max-width: 768px)").matches) return;
    try {
      localStorage.setItem(SIDEBAR_KEY, sidebarOpen ? "1" : "0");
    } catch (e) {
      log.warn("storage.write_failed", "侧栏开合持久化失败，不影响本次切换 key=" + SIDEBAR_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarOpen]);
  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_WIDTH_KEY, String(sidebarWidth));
    } catch (e) {
      log.warn("storage.write_failed", "侧栏宽度持久化失败，不影响本次拖拽 key=" + SIDEBAR_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(RIGHT_PANEL_WIDTH_KEY, String(rightPanelWidth));
    } catch (e) {
      log.warn("storage.write_failed", "右侧终端面板宽度持久化失败，不影响本次拖拽 key=" + RIGHT_PANEL_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [rightPanelWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(TABS_BY_THREAD_KEY, JSON.stringify(tabsByThread));
      // 旧版本的单值模型已失效：留着只会让回退版本读到错结构的记忆，顺手清掉。
      localStorage.removeItem("tree.mainViewByThread");
      localStorage.removeItem("tree.mainView");
      // 面板开合已并入 tabsByThread 按 Thread 存，旧全局单值键顺手清掉。
      localStorage.removeItem("tree.rightPanelOpen");
    } catch (e) {
      log.warn("storage.write_failed", "主视图 Tab 持久化/旧键清理失败，不影响本次切换 key=" + TABS_BY_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [tabsByThread]);
  useEffect(() => {
    try {
      if (selectedThreadId) localStorage.setItem(SEL_THREAD_KEY, selectedThreadId);
    } catch (e) {
      log.warn("storage.write_failed", "选中 Thread 持久化失败，不影响本次选中 key=" + SEL_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [selectedThreadId]);

  // 删 Thread 清 tabs 单点：本地删除与 SSE 删除（useLiveFeed onThreadGone）共用，只摘 drop 集，
  // 不按 threads 列表剪枝（那会误删未加载/存档 Thread 的记忆）。
  const removeThreadTabs = useCallback((drop: Set<string>) => {
    setTabsByThread((prev) => withoutThreadTabs(prev, drop));
  }, []);

  // 流式增量 + SSE 订阅收敛到 useLiveFeed（rAF 节流聚合 delta，终态清增量并拉全量兜底）。
  // branch.deleted 跨端同步由 useLiveFeed 摘 Branch + 摘其下 Thread（各 Thread thread.deleted 先行）。
  const { liveMap, setLiveMap } = useLiveFeed({
    online,
    showArchived,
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

  // 底栏两段清零已改渲染期派生（见 gitSnap/ctxSnap 处），这里不再同步清零。

  // 底栏 git 轮询：选中变化即刷一次 + 5s 一轮 + 窗口聚焦刷（切回来看最新）。
  // 后端按 path 3s 缓存，大仓也不轰；tool 跑完/切分支靠下一轮收敛，不另订阅 SSE。
  // 失败不清旧值（比如 git 二进制缺失的瞬间抖动），下轮再试。
  usePolling(online && !!selectedThreadId, 5000, selectedThreadId, (current) => {
    getGitStatus(selectedThreadId)
      .then((g) => { if (current()) setGitSnap({ tid: selectedThreadId, v: g.isGit ? g : null }); })
      .catch((e) => log.warn("app.git_status_poll_failed", "Git 状态轮询失败，保留旧值 thread=" + selectedThreadId, e));
  });

  // 底栏容量轮询：与 git 段同节奏。后端契约未上线前请求可能 404/501：
  // 失败静默保留旧值（或空态），不编假数据、不闪空树。
  usePolling(online && !!selectedThreadId, 5000, selectedThreadId, (current) => {
    getThreadContext(selectedThreadId)
      .then((c) => { if (current()) setCtxSnap({ tid: selectedThreadId, v: c }); })
      .catch((e) => log.warn("app.context_poll_failed", "底栏容量轮询失败，保留旧值 thread=" + selectedThreadId, e));
  });

  // 推拉结果 5s 自动消失：新结果重开计时，旧 timer 清掉防串台。
  useEffect(() => {
    if (!gitNotice) return;
    const t = window.setTimeout(() => setGitNotice(null), 5000);
    return () => window.clearTimeout(t);
  }, [gitNotice]);

  // 底栏推拉：飞行中禁用（后端同 workspace 串行，409 兜底）；
  // 成功用回包 git 直接刷底栏，不等下一轮 5s 轮询；失败原文展示在底栏 notice。
  const handleGitAction = useCallback(
    async (kind: "push" | "pull") => {
      // 同步 ref 守卫：连点两次在 state 提交前也能拦住（旧代码只读 state 可能双发）。
      if (!selectedThreadId || gitBusyRef.current) return;
      gitBusyRef.current = kind;
      setGitBusy(kind);
      setGitNotice(null);
      try {
        const r = kind === "push" ? await gitPush(selectedThreadId) : await gitPull(selectedThreadId);
        if (r.git) setGitSnap({ tid: selectedThreadId, v: r.git.isGit ? r.git : null });
        setGitNotice({ ok: true, text: r.message });
      } catch (e) {
        log.warn("app.git_action_failed", "Git 推拉失败 kind=" + kind + " thread=" + selectedThreadId, e);
        setGitNotice({ ok: false, text: toErrorMessage(e) });
      } finally {
        gitBusyRef.current = null;
        setGitBusy(null);
      }
    },
    [selectedThreadId],
  );

  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  // branches 只装 ID：Branch 内Thread 走摘要列表接口拉摘要（含 SubThread），选中项全量由驻留 effect 补拉。
  // 冷启动空库：branches 可为空，后端不再自动建 Branch，首屏即空态引导新建 Branch。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [brs, ps] = await Promise.all([
          listBranches(),
          listProviders().catch((e): ProviderInfo[] => { log.warn("app.providers_load_failed", "启动供应商列表加载失败，按空列表继续", e); return []; }),
        ]);
        try {
          const d = await getDefaults();
          if (!cancelled) setDefaults(d);
        } catch (e) {
          log.warn("app.defaults_load_failed", "启动默认配置加载失败，SubThread 回落父主模型", e);
          // 默认配置拉不到不阻塞启动，SubThread回落走父主模型
        }
        if (cancelled) return;
        setOnline(true);
        setProviders(ps);
        setBackendText("connected（/api）");
        setBranches(brs);
        // 多个 Branch并存：恢复上次展开的Branch（过滤掉已不存在的），无记录则回退上次选中/首个 Branch；
        // 各Branch独立拉摘要，互不干扰。SEL_BRANCH_KEY 只做一次性迁移。
        const storedOpen = loadStoredList(OPEN_BRANCHES_KEY).filter((id) => brs.some((b) => b.id === id));
        const storedBranch = loadStored("tree.selectedBranchId");
        const firstBranch = brs[0];
        const initialOpen =
          storedOpen.length > 0
            ? storedOpen
            : [
                storedBranch && brs.some((b) => b.id === storedBranch)
                  ? storedBranch
                  : (firstBranch?.id ?? ""),
              ].filter((id) => id !== "");
        try {
          localStorage.removeItem("tree.selectedBranchId");
        } catch (e) {
          log.warn("storage.remove_failed", "旧选中 Branch键清理失败 key=tree.selectedBranchId", e);
          // 忽略无痕/禁用存储
        }
        if (cancelled) return;
        setOpenBranchIds(initialOpen);
        // 单个 Branch摘要拉取失败不拖垮整屏（保持旧 fan-out 的逐条容错口径）；
        // loadedRef 只记拉成功的Branch，失败 Branch展开时还能重试。
        const summaries = await Promise.all(
          initialOpen.map(async (id) => {
            try {
              const s = await loadBranchFullThreads(brs.find((b) => b.id === id));
              loadedRef.current.add(id);
              return s;
            } catch (e) {
              log.warn("app.branch_summaries_load_failed", "单个 Branch摘要加载失败，保持未加载态 branch=" + id, e);
              return [];
            }
          }),
        );
        if (cancelled) return;
        const full = summaries.flat();
        setThreads(full);
        // 启动空闲查一次更新：失败静默（不打扰），有更新只打小红点。
        fetchVersion()
          .then((v) => {
            if (!cancelled && v.hasUpdate) setHasUpdate(true);
          })
          .catch((e) => log.warn("app.update_check_failed", "启动更新检查失败，不打扰用户", e));
        const storedThread = loadStored(SEL_THREAD_KEY);
        if (storedThread && full.some((t) => t.id === storedThread)) {
          setSelectedThreadId(storedThread);
        } else {
          const visible = full.filter((t) => t.status !== "archived");
          setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
        }
      } catch (e) {
        log.error("app.startup_failed", "启动初始化失败，进入离线空态", e);
        if (!cancelled) {
          setOnline(false);
          setBackendText(OFFLINE_BACKEND);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  const visibleThreads = useMemo(
    () => (showArchived ? threads : threads.filter((t) => t.status !== "archived")),
    [threads, showArchived],
  );
  const archivedCount = useMemo(
    () => threads.filter((t) => t.status === "archived").length,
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
        .filter(
          (t) => t.parentThreadId === selectedThreadId && (showArchived || t.status !== "archived"),
        )
        .slice()
        .reverse(),
    [threads, selectedThreadId, showArchived],
  );
  // SubThread 的父 Thread（同 Branch 摘要必在并集内；缺失=孤儿/未加载，快捷入口不渲染死链）。
  const parentThread = useMemo(
    () =>
      selected?.parentThreadId
        ? threads.find((t) => t.id === selected.parentThreadId)
        : undefined,
    [threads, selected],
  );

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

  // 新建 Branch：直接拉系统框，选定即建 Branch（标题后端取目录名），成功追加并展开；
  // 取消静默收场，失败走底栏 backend 展示。返回新建 Branch，无新建返回 null。
  const handlePickAndCreateBranch = useCallback(async (): Promise<Branch | null> => {
    if (!online || branchPicking) return null;
    setBranchPicking(true);
    setBackendText("等待系统选择…");
    try {
      const picked = await pickNativeDir();
      if (picked.cancelled || typeof picked.path !== "string" || picked.path === "") {
        setBackendText("connected（/api）");
        return null;
      }
      const nb = await createBranch({ path: picked.path });
      setBranches((prev) => [...prev, nb]);
      setOpenBranchIds((prev) => (prev.includes(nb.id) ? prev : [...prev, nb.id]));
      loadedRef.current.add(nb.id);
      setBackendText("connected（/api）");
      return nb;
    } catch (e) {
      log.warn("app.create_branch_failed", "新建 Branch 失败", e);
      setBackendText(`新建 Branch 失败：${toErrorMessage(e)}`);
      return null;
    } finally {
      setBranchPicking(false);
    }
  }, [online, branchPicking]);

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
        setBackendText("删除失败：运行中稍后重试，见控制台");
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
        const order = displayOrder(branches, threads, showArchived);
        setSelectedThreadId(neighborAfterDelete(order, drop, id));
      }
    },
    [threads, selectedThreadId, showArchived, branches, removeThreadTabs],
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
        const order = displayOrder(nextBranches, nextThreads, showArchived);
        setSelectedThreadId(order[0]?.id ?? "");
      }
      setBackendText("connected（/api）");
    },
    [branches, threads, selectedThreadId, showArchived, removeThreadTabs],
  );

  const handleArchive = useCallback(
    async (id: string, archived: boolean) => {
      try {
        await archiveThread(id, archived);
      } catch (e) {
        log.warn("app.archive_thread_failed", `${archived ? "归档" : "取消归档"} Thread 失败 id=${id}`, e);
        setBackendText(`${archived ? "归档" : "取消归档"}失败，见控制台`);
        return;
      }
      setThreads((prev) =>
        prev.map((t) =>
          t.id === id ? { ...t, status: archived ? ("archived" as const) : ("pending" as const) } : t,
        ),
      );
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
      if (archived && !showArchived && selectedThreadId === id) {
        // 归档后该 Thread 从展示序消失：与 handleDelete 同口径，焦点落到展示序里紧挨着上面的存活项（无上面则取下面）。
        const order = displayOrder(branches, threads, showArchived);
        setSelectedThreadId(neighborAfterDelete(order, new Set([id]), id));
      }
    },
    [branches, threads, selectedThreadId, showArchived],
  );

  // 状态栏=主模型（只改 Thread 显式）：子选中禁用。
  // 主：PUT /provider 改显式为唯一来源；POST /current 仅同步运行时快照做展示与老空主迁移兜底，不参与新主解析。
  // 返回是否成功：底栏走 void 包装，设置页点击复用同一三步链并据此在弹窗内提示。
  const switchMainModel = useCallback(
    async (next: StatusInfo): Promise<boolean> => {
      // 选择三字段已改为直派生：本函数只做后端写入（PUT/切快照），成功回写 threads/providers
      // 后派生自更新，下拉不再乐观双写；失败只写 backend 瞬时文案，三字段保持后端真值。
      if (!online) {
        return false;
      }
      if (selected?.parentThreadId) {
        setBackendText("SubThread 模型请在设置的「子线程默认」配");
        return false;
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
          setBackendText(`思考强度未改：${toErrorMessage(e)}`);
          return false;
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
            setBackendText(`Thread 模型未改：${toErrorMessage(e)}`);
            return false;
          }
        }
        return true;
      } catch (e) {
        log.warn("app.provider_switch_failed", `切换 provider 失败 provider=${next.provider} model=${next.model ?? ""}`, e);
        setBackendText("切换失败，见控制台");
        return false;
      }
    },
    [online, status, selected, selectedThreadId],
  );
  const handleStatusChange = useCallback(
    (next: StatusInfo) => { void switchMainModel(next); },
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
      void saveThreadDraft(selectedThreadId, toPersistableDoc(doc) as unknown as Record<string, unknown> | null).catch(
        (e: unknown) => {
          log.warn(
            "app.terminal_insert_draft_save_failed",
            "终端选中插入草稿落盘失败（内存草稿仍在，切回 Thread 可见）thread=" + selectedThreadId,
            e,
          );
        },
      );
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
  // 关面板焦点归位（× / 最后窗格 exit / 开关钮关闭共用）：焦点在面板内、开关钮上或已落 body 时才接管，
  // 免得程序化关闭抢走别处正在用的焦点；Thread Tab 在场时借 pendingFocus 由 TailInput 聚焦末尾自清，
  // 否则下一帧（提交后）回面板开关钮，避免 inert/卸载把焦点留在正在消失的节点上。
  const restoreFocusAfterPanelClose = useCallback(() => {
    const ae = document.activeElement;
    const inPanel = ae instanceof HTMLElement && ae.closest(".right-panel") !== null;
    const onToggle = ae instanceof HTMLElement && ae.closest('[aria-label="右侧终端面板开关"]') !== null;
    if (!inPanel && !onToggle && ae && ae !== document.body) return;
    if (selectedThreadId && document.querySelector(".main .tail-editor")) {
      setPendingFocusThreadId(selectedThreadId);
      return;
    }
    requestAnimationFrame(() => {
      document.querySelector<HTMLElement>('[aria-label="右侧终端面板开关"]')?.focus();
    });
  }, [selectedThreadId]);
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
  const handleSidebarToggleArchived = useCallback(() => setShowArchived((v) => !v), []);
  // 新建聚焦消费：TailInput 聚焦一次即清，免得切走再回来又抢焦点。
  const handleFocusConsumed = useCallback(() => setPendingFocusThreadId(null), []);
  // StatusBar 当前非 memo，也一并稳定引用：避免日后包 memo 时再被 inline 击穿。
  const handleStatusBarChange = useCallback((next: StatusInfo) => { void handleStatusChange(next); }, [handleStatusChange]);
  const handleStatusBarOpenSettings = useCallback(() => setSettingsOpen(true), []);
  const handleStatusBarStop = useCallback(() => { void handleStop(); }, [handleStop]);

  const live = selectedThreadId ? (liveMap[selectedThreadId] ?? EMPTY_LIVE_BUF) : EMPTY_LIVE_BUF;
  // 主视图分支：默认只 Thread；没有动态 Tab 时不渲染改动/终端任何内容区。
  const showDiff = activeTab === "diff" && branches.length > 0;
  const showThread = activeTab === "thread";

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
        threads={visibleThreads}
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
        showArchived={showArchived}
        onToggleArchived={handleSidebarToggleArchived}
        archivedCount={archivedCount}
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
            ☰ Thread
          </button>
          <span className="mobile-topbar-title">{selected?.title || "tree"}</span>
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
        {/* 按 threadId 为键整块重挂：切换时走 thread-enter 淡入（见 styles.css），遮终端 snapshot 回放延迟的闪动 */}
        <div className="thread-switch" key={selectedThreadId || "none"}>
        {showDiff && (
          <div className="scroll">
            {selectedThreadId ? (
              <GitDiffView key={selectedThreadId} threadId={selectedThreadId} />
            ) : (
              <div className="stream-empty">先选一个 Thread，再看它的工作区改动</div>
            )}
          </div>
        )}
        {showThread && (
          <div className={selected?.status === "running" ? "scroll streaming" : "scroll"} ref={scrollRef}>
            {branches.length === 0 ? (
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
              </div>
            ) : (
              <BlockStream
                thread={selected}
                parentThread={parentThread}
                childSubThreads={childrenThreads}
                switching={switchingThreadId !== "" && switchingThreadId === selectedThreadId}
                onOpenThread={handleSelectThread}
                onSend={handleSend}
                sending={sending}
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
              <TerminalView
                threadId={selectedThreadId}
                active={visible}
                onInsertToThread={handleInsertTerminalText}
                onSendToThread={handleSendTerminalText}
              />
            </div>
          );
          })}
        </div>
      </main>
      {panelMount && (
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
      )}
      <StatusBar status={status} usage={selected?.usage ?? null} context={ctxInfo} git={gitStatus} workdir={selected?.workspaces?.[0]?.Path ?? ""} onChange={handleStatusBarChange} providers={providers} disabled={isSubSelected} isSubThread={isSubSelected} disabledHint="SubThread 模型请在设置的「子线程默认」配，底栏只改 Thread" canStop={selected?.status === "running"} stopping={stopping} onStop={handleStatusBarStop} gitBusy={gitBusy} gitNotice={gitNotice} onGitAction={handleGitAction} onOpenDiff={handleOpenDiff} />
      {settingsOpen && (
        <div className="dialog-mask" onClick={() => setSettingsOpen(false)}>
          <div
            className="dialog settings-dialog"
            role="dialog"
            aria-label="设置"
            onClick={(e) => e.stopPropagation()}
          >
            <Settings online={online} providers={providers} onProvidersChange={setProviders} currentSelection={{ provider: status.provider, model: status.model }} switchDisabledReason={isSubSelected ? "当前选中的是子线程，请在「子线程默认」配" : undefined} onSwitchModel={handleSettingsSwitchModel} onClose={() => {
            setSettingsOpen(false);
            getDefaults().then((d) => setDefaults(d)).catch((e) => log.warn("app.defaults_refetch_failed", "关闭设置后补拉默认配置失败", e));
          }} />
          </div>
        </div>
      )}
    </div>
  );
}
