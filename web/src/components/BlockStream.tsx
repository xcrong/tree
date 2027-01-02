import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Message, QuoteAnchor, Thread } from "../types";
import { answerAsk, type PromptBlock } from "../api/client";
import MessageNav from "./MessageNav";
import CommentsRail from "./CommentsRail";
import CommentsDrawer from "./CommentsDrawer";
import { CommentsContext, type CommentsContextValue, type CommentsController } from "./CommentsContext";
import { revealCommentSource, type RevealResult } from "./quoteAnchor";
import { FOLLOW_GAP, isScrollRestoring, shouldShowBackToBottom, useFollowBottom } from "../hooks/useFollowBottom";
import { shouldShowLive } from "../utils/visible";
import { liveKey, segKey, tailKey } from "../utils/streamKeys";
import { splitSegs, type SegRange } from "../utils/segSplit";
import { atScrollBottom, buildMsgNavItems, navJumpOffset, navRailBand, pickActiveNavId, readingLineOffset, type NavSegRect } from "../utils/msgNav";
import { SegView } from "./SegView";
import PixelTree from "./PixelTree";
import { TreeGrove } from "./TreeCursor";
import { isSuperThread } from "../utils/superThread";
import TailInput from "./TailInput";
import SelectionQuote from "./SelectionQuote";
import QuoteSourceHighlight from "./QuoteSourceHighlight";
import LiveMarkdown from "./LiveMarkdown";
import PendingSteerBubbles from "./PendingSteerBubbles";
import { EMPTY_LIVE_BUF, type LiveBuf } from "../hooks/liveBuf";
import { Icon } from "./icons";
import { useT } from "../i18n";
import { showToast } from "../utils/toast";
import { shell } from "./shellClasses";
import { stream } from "./streamClasses";

// 中央单文档（Notion 形）：纯 React 只读渲染 + 尾部 TipTap 输入。
// 历史是 React（react-markdown + 纯组件），流式尾块是 LiveMarkdown（同样 markdown，rAF 节流后只重渲染尾块），输入是单 TipTap 实例。
// 块规则与旧版一致：标题 h1 = title；user 原话 -> 引用块；assistant 正文 -> markdown 排版；
// reasoning -> 折叠思考块；toolcall+toolresult 按 ToolID 配对、按原顺序穿插各一张 toolrun 折叠块
//（Delta 式 `$ name ›`）；spawn 调用在调用位置内联 SubThread 卡（点行进子线程、「查看指令」展派发全文）；done 在 user 消息位置内联一行卡（默认首行、「查看回报」展全文）。
// 流式期 LiveMarkdown 渲染累积串（半截围栏预览补齐），completed 后全量 React 重渲染接管。

// 空消息列表单例：thread.messages 缺失时给稳定引用，免得 QuoteSourceHighlight 每次渲染都重算高亮。
const EMPTY_MESSAGES: Message[] = [];

// 段窗口化后未访段用估值占位，跳转算出的落点会随途经段挂载/实测漂移
//（th_408 首跳实测偏 238px）。滚停后再按目标真实 rect 做落点校正（最多 4 次），
// 用户一接管（滚轮/指针/按键）立即弃权；限 150 帧自停，不留常驻监听/循环。
// landTop 是调用方按阅读线算出的落点（目标段上缘距滚区视口顶的 px，见 navJumpOffset）。
// onDone 在滚停落定（或用户接管中断/被下一趟跳转中止）后回调一次：宿主据此解掉「跳转期钉住高亮」。
// 返回中止函数：连点两项时宿主先中止上一趟，免得旧目标的校正循环把 scrollTop 又拽回去。
function settleJumpTarget(scroller: HTMLElement, el: HTMLElement, landTop: number, onDone?: () => void): () => void {
  let frames = 0;
  let lastTop = scroller.scrollTop;
  let still = 0;
  let fixes = 0;
  let cancelled = false;
  let finished = false;
  const cancel = () => {
    cancelled = true;
  };
  const opts: AddEventListenerOptions = { capture: true, passive: true };
  window.addEventListener("wheel", cancel, opts);
  window.addEventListener("touchstart", cancel, opts);
  window.addEventListener("keydown", cancel, opts);
  scroller.addEventListener("pointerdown", cancel, opts);
  const finish = () => {
    // 幂等：中止（外部调用）与在途 rAF 的 step 都会走到这，onDone 只能回调一次。
    if (finished) return;
    finished = true;
    window.removeEventListener("wheel", cancel, opts);
    window.removeEventListener("touchstart", cancel, opts);
    window.removeEventListener("keydown", cancel, opts);
    scroller.removeEventListener("pointerdown", cancel, opts);
    onDone?.();
  };
  const step = () => {
    frames++;
    if (cancelled || frames > 150) {
      finish();
      return;
    }
    const top = scroller.scrollTop;
    if (Math.abs(top - lastTop) > 1) {
      // smooth 动画期间只观察，等滚停两帧后才校正。
      lastTop = top;
      still = 0;
      requestAnimationFrame(step);
      return;
    }
    still++;
    const delta = el.getBoundingClientRect().top - scroller.getBoundingClientRect().top - landTop;
    if (still >= 2 && Math.abs(delta) > 1 && fixes < 4) {
      fixes++;
      scroller.scrollTop = top + delta;
      lastTop = scroller.scrollTop;
      still = 0;
    } else if (still >= 4) {
      finish();
      return;
    }
    requestAnimationFrame(step);
  };
  requestAnimationFrame(step);
  return () => {
    cancelled = true;
    finish();
  };
}

// 段壳常驻 DOM（锚点 #seg-*、scrollIntoView 依赖它）。段内容恒渲染、不再卸载：
// 离屏渲染裁剪交给 CSS content-visibility:auto（见 streamClasses 的 seg），
// 滚动连续性与 Ctrl+F/定位不被窗口化卸载破坏；长历史靠数据分页只加载最近轮次。
function SegShell({
  segKeyStr,
  hasAnchor,
  children,
}: {
  segKeyStr: string;
  hasAnchor: boolean;
  children: ReactNode;
}) {
  return (
    <section
      className={stream.seg}
      id={hasAnchor ? `seg-${segKeyStr}` : undefined}
      data-seg-key={segKeyStr}
      data-seg-mounted="1"
    >
      {children}
    </section>
  );
}

// 历史流：memo 冻住，已完成的消息 delta 期不再重解析。
// 父（BlockStream）每次 live 更新都会重渲染，但此处 props（thread 引用）不变即整棵跳过，
// 只有 assistant_appended/tool_finished/completed 带来的消息更新才会真正重跑 ReactMarkdown。
const ThreadHistory = memo(function ThreadHistory({
  thread,
  segs,
  childrenById,
  onOpenThread,
  onFork,
  onAnswerAsk,
}: {
  thread: Thread;
  segs: SegRange[];
  childrenById: Map<string, Thread>;
  onOpenThread: (id: string) => void;
  onFork?: (threadId: string, messageIndex: number) => void;
  /** ask_user 回答回调（BlockStream 按 thread.id 稳定绑定）：成功后状态靠 SSE/快照收敛。 */
  onAnswerAsk?: (askId: string, answer: { optionIndex: number } | { freeText: string }) => Promise<void>;
}) {
  const msgs = thread.messages ?? [];
  // dispatch 来源只取父 Thread（parentThreadId）；Branch Branch 只装 ID，不下发指令。
  const dispatchSrc = thread.parentThreadId || "—";

  return (
    <>
      {segs.map((seg) => {
        const sk = segKey(msgs, seg);
        return (
          <SegShell key={sk} segKeyStr={sk} hasAnchor={seg.userIdx !== null}>
            <SegView
              msgs={msgs}
              seg={seg}
              dispatchSrc={dispatchSrc}
              threadId={thread.id}
              childrenById={childrenById}
              onOpenThread={onOpenThread}
              onFork={thread.parentThreadId ? undefined : onFork}
              recaps={thread.recaps}
              messagesFrom={thread.messagesFrom ?? 0}
              pendingAsk={thread.pendingAsk}
              onAnswerAsk={onAnswerAsk}
            />
          </SegShell>
        );
      })}
    </>
  );
},
// delta 期历史零重解析：只认 messages 引用 / 父 ID / 状态 / 子卡 Map / 回调 / 窗口版本，
// 其余字段变了也跳过（ThreadHistory 只吃这几样）。
// 实时摘要已改为 LiveMarkdown 直出，不再拼进 messages，故 thread 引用只在全量刷新时变。
(a, b) =>
  a.thread.messages === b.thread.messages &&
  a.segs === b.segs &&
  a.thread.id === b.thread.id &&
  a.thread.parentThreadId === b.thread.parentThreadId &&
  a.thread.status === b.thread.status &&
  a.thread.recaps === b.thread.recaps &&
  // pendingAsk 单独变化（ask_changed 挂起/回答）必须击穿 memo：否则问题卡可答态不刷新。
  a.thread.pendingAsk === b.thread.pendingAsk &&
  a.childrenById === b.childrenById &&
  a.onOpenThread === b.onOpenThread &&
  a.onFork === b.onFork &&
  a.onAnswerAsk === b.onAnswerAsk &&
  a.thread.messagesFrom === b.thread.messagesFrom,
);

// 历史去重（终态幽灵最后一道防线，不动 visible.ts 口径）：
// 全量回来后历史已含落盘正文，若 live 各可见字段都被末尾 assistant 收录即视为重复，
// 调用方此时不挂 LiveMarkdown，防“历史一条 + Live 又一条”双影与树林/格言残留。
// - compact 是压缩进度独立块、从不落盘：有可见内容即非重复，直接返回 false。
// - 只看最后一条有块的 assistant 消息：流中 history 滞后时 live 更长，不会被误判重复。
// - 空 live（全空白）返回 false，交由 shouldShowLive 决定挂不挂，此处不抢口径。
// 历史侧四字段聚合按 messages 数组引用缓存（WeakMap）：running 期每帧重渲染不必重跑 filter+join，
// 键只认 messages 数组本身、不认 thread 对象（thread 每次状态/全量更新都会换新引用，认它缓存必碎）。
// 缓存正确性依赖全仓 messages 不可变约定（append 展开新数组、全量替换），与 ThreadHistory memo 的
// messages 引用比较同假设；若将来有人原地 mutate messages 数组，此缓存与 ThreadHistory memo 会一起
// 失效——那是既有约定的固有风险，不是本缓存新增。live 侧不入缓存，逐字现算、逐项 includes，口径不变。
type HistAggregates = {
  none: boolean;
  text: string;
  thinking: string;
  summary: string;
  tool: string;
};
const histAggCache = new WeakMap<Message[], HistAggregates>();

function historyAggregates(msgs: Message[]): HistAggregates {
  const hit = histAggCache.get(msgs);
  if (hit) return hit;
  const norm = (s: string): string => s.trim();
  let last: Message | null = null;
  for (let i = msgs.length - 1; i >= 0; i--) {
    const m = msgs[i];
    if (m.Role === "assistant" && (m.Blocks ?? []).length > 0) {
      last = m;
      break;
    }
  }
  let agg: HistAggregates;
  if (!last) {
    agg = { none: true, text: "", thinking: "", summary: "", tool: "" };
  } else {
    const blocks = last.Blocks ?? [];
    agg = {
      none: false,
      text: norm(blocks.filter((b) => b.Kind === "text").map((b) => b.Text ?? "").join("\n\n")),
      thinking: norm(blocks.filter((b) => b.Kind === "reasoning").map((b) => b.Text ?? "").join("\n")),
      summary: norm(
        blocks.filter((b) => b.Kind === "reasoning_summary").map((b) => b.Text ?? "").join("\n"),
      ),
      tool: norm(
        blocks
          .filter((b) => b.Kind === "toolcall")
          .map((b) => [b.Name ?? "", b.Args ?? ""].filter(Boolean).join(" "))
          .join("\n"),
      ),
    };
  }
  histAggCache.set(msgs, agg);
  return agg;
}

export function isLiveDuplicateOfHistory(thread: Thread | undefined, live: LiveBuf): boolean {
  if (!thread) return false;
  const norm = (s: string): string => s.trim();
  const settled = live.reasoning ?? [];
  // 已结束思考块已从走马灯字段清空，判重时按后端落盘同口径（多块换行拼接）并回思考/摘要。
  const joinBlocks = (kind: "reasoning" | "summary", tail: string): string =>
    norm(
      [...settled.filter((r) => r.kind === kind).map((r) => r.text), tail]
        .filter((s) => s.trim() !== "")
        .join("\n"),
    );
  const lvText = norm(live.text ?? "");
  const lvThinking = joinBlocks("reasoning", live.thinking ?? "");
  const lvSummary = joinBlocks("summary", live.summary ?? "");
  const lvTool = norm(live.tool ?? "");
  if (norm(live.compact ?? "") !== "") return false;
  if (!lvText && !lvThinking && !lvSummary && !lvTool) return false;
  const agg = historyAggregates(thread.messages ?? []);
  if (agg.none) return false;
  const histText = agg.text;
  const histThinking = agg.thinking;
  const histSummary = agg.summary;
  const histTool = agg.tool;
  const pairs: Array<[string, string]> = [
    [lvText, histText],
    [lvThinking, histThinking],
    [lvSummary, histSummary],
    [lvTool, histTool],
  ];
  for (const [lv, hi] of pairs) {
    if (!lv) continue;
    if (!hi) return false;
    if (!hi.includes(lv)) return false;
  }
  return true;
}

export default function BlockStream({
  thread,
  parentThread,
  subSummary,
  childSubThreads,
  switching = false,
  onOpenThread,
  onSend,
  sending,
  live = EMPTY_LIVE_BUF,
  autoFocusThread = false,
  onAutoFocused,
  onFork,
  comments,
  paused = false,
  resuming = false,
  onResume,
  onLoadEarlier,
}: {
  thread: Thread | undefined;
  /** SubThread 的父 Thread：有值时流尾出「回到父 Thread」快捷入口（阅读落点在底部）；顶层 Thread 恒 undefined。 */
  parentThread?: Thread;
  /** 当前 Thread 的直属子任务汇总（App 按 threads 列表算好传入）：running+failed>0 时标题区下方出一行。 */
  subSummary?: { running: number; failed: number } | null;
  childSubThreads: Thread[];
  /** 切入本 Thread的补拉在途（App handleSelectThread）：底部放加载动画，拉到即收。 */
  switching?: boolean;
  onOpenThread: (id: string) => void;
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
  sending: boolean;
  live?: LiveBuf;
  /** 移动端侧栏新建后聚焦输入：true 时 TailInput 挂载即 focus，聚焦完回调消费。 */
  autoFocusThread?: boolean;
  onAutoFocused?: () => void;
  /** 用户消息「从此处分叉」：由 App 落后端 fork 并切到新 Thread。 */
  onFork?: (threadId: string, messageIndex: number) => void;
  /** 边注评论控制器（App 的 useComments）；SelectionQuote 与 CommentsRail 共用。 */
  comments?: CommentsController;
  /** 选中 Thread 处于暂停态（paused/suspended）：尾部编辑器内出「继续」钮（不发送新消息，仅重启 loop）。 */
  paused?: boolean;
  /** 继续请求飞行中：钮显「继续中…」并禁重入。 */
  resuming?: boolean;
  /** 调后端 POST /api/threads/{id}/resume。 */
  onResume?: () => void;
  /** 懒加载更早一页消息（分页窗口前移）；返回是否真的加载到了更早内容。 */
  onLoadEarlier?: (threadId: string) => Promise<boolean>;
}) {
  const t = useT();
  // ask_user 回答：按 thread.id 稳定绑定（ThreadHistory memo 比较回调引用，delta 期不击穿）；
  // 只落后端，卡片状态靠 ask_changed/tool_finished 收敛，不本地乐观翻转。
  const threadIdForAsk = thread?.id ?? "";
  const onAnswerAsk = useCallback(
    (askId: string, answer: { optionIndex: number } | { freeText: string }) =>
      answerAsk(threadIdForAsk, askId, answer),
    [threadIdForAsk],
  );
  // SubThread Map 按签名 memo：childSubThreads 数组每次 filter 都是新引用，按签名冻住，
  // 否则 ThreadHistory 的 memo 会被新 Map 击穿，delta 期历史照样全量重解析。
  // 签名每渲染算一遍（SubThread 数小，成本低于 JSON.stringify 旧写法），Map 只依赖签名。
  const childSig = childSubThreads.map((c) => `${c.id}:${c.status}:${c.title}`).join("|");
  const childrenById = useMemo(
    () => new Map(childSubThreads.map((c) => [c.id, c] as const)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [childSig],
  );

  const wrapRef = useRef<HTMLDivElement | null>(null);
  // 目录浮层本体：可用竖向带跟滚动量测现写 inline style（不走 state，免得每帧重渲整棵流）。
  const navRef = useRef<HTMLElement | null>(null);
  // 跳转进行中钉住被点的那项：平滑滚动途中阅读线会扫过中间各段，不钉的话高亮会顺路翻一圈。
  // 滚停/用户接管（settleJumpTarget 的 onDone）即解钉，之后交回滚动位置判定。
  const jumpPinRef = useRef<string | null>(null);
  // 在途的落点校正循环中止函数（连点两项时先停上一趟，见 handleJump）。
  const settleAbortRef = useRef<(() => void) | null>(null);
  const getScroller = useCallback(() => (wrapRef.current?.closest(".scroll") as HTMLElement | null) ?? null, []);
  // 新段跟随与 LiveMarkdown 共用 useFollowBottom 状态机（各挂一份监听、同源同步，见 hook 文件头）。
  const followingRef = useFollowBottom(getScroller);
  const prevCountRef = useRef(0);

  const msgs = thread?.messages ?? EMPTY_MESSAGES;
  const segs = useMemo(() => splitSegs(msgs), [msgs]);
  const hasEarlier = (thread?.messagesFrom ?? 0) > 0;
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const loadingEarlierRef = useRef(false);
  // 抽屉开合带 thread 快照：切 Thread 渲染期派生为关，不跨 Thread 串话。
  const [drawerSnap, setDrawerSnap] = useState<{ tid: string; open: boolean }>({ tid: "", open: false });
  const commentsDrawerOpen = drawerSnap.tid === (thread?.id ?? "") && drawerSnap.open;
  const setCommentsDrawerOpen = useCallback(
    (open: boolean) => setDrawerSnap({ tid: thread?.id ?? "", open }),
    [thread?.id],
  );
  const unresolvedComments = (comments?.comments ?? []).filter((c) => c.status === "open").length;

  // 懒加载更早一页并保持阅读位置：prepend 后按高度差补偿 scrollTop，视口内容不跳。
  const loadEarlier = useCallback(async (): Promise<boolean> => {
    const tid = thread?.id ?? "";
    if (!tid || !onLoadEarlier || loadingEarlierRef.current) return false;
    loadingEarlierRef.current = true;
    setLoadingEarlier(true);
    const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
    const prevHeight = scroller?.scrollHeight ?? 0;
    const prevTop = scroller?.scrollTop ?? 0;
    try {
      const loaded = await onLoadEarlier(tid);
      if (loaded && scroller) {
        await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
        scroller.scrollTop = prevTop + (scroller.scrollHeight - prevHeight);
      }
      return loaded;
    } finally {
      loadingEarlierRef.current = false;
      setLoadingEarlier(false);
    }
  }, [thread?.id, onLoadEarlier]);

  // 向上滚近顶部自动懒加载（按钮兜底同入口）；恢复滚动期不触发，防首屏误拉。
  useEffect(() => {
    if (!hasEarlier) return;
    const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
    if (!scroller) return;
    const onScroll = () => {
      if (scroller.scrollTop < 600 && !isScrollRestoring()) void loadEarlier();
    };
    scroller.addEventListener("scroll", onScroll, { passive: true });
    return () => scroller.removeEventListener("scroll", onScroll);
  }, [hasEarlier, loadEarlier, thread?.id]);

  // 回到底部钮显隐：followingRef 是 ref 变化不促渲染，故自持一份带 thread 快照的态
  //（切 Thread 渲染期派生为 false，不残留上一 Thread 的显示）。
  const [backSnap, setBackSnap] = useState<{ tid: string; show: boolean }>({ tid: "", show: false });
  const showBackToBottom = backSnap.tid === (thread?.id ?? "") && backSnap.show;

  // 右侧目录：只收真用户发言段（见 utils/msgNav），SubThread done 回调造成的段不进目录。
  // 只依赖 messages 引用：标题/状态/用量变化不再重建目录，且切 thread 时 messages 本就
  // 换引用，不必再列 thread.id（exhaustive-deps）。
  const navItems = useMemo(() => buildMsgNavItems(thread?.messages ?? []), [thread?.messages]);

  // activeId 带 thread 快照：切 Thread 渲染期派生回首段，不用 effect 同步清零
  //（set-state-in-effect）；滚动回调写的 active 是当前 thread 的。首屏位置仍交
  // useScrollMemory 恢复，这里不抢滚。
  const [activeSnap, setActiveSnap] = useState<{ tid: string; id: string | null }>({ tid: "", id: null });
  const activeId = activeSnap.tid === (thread?.id ?? "") ? activeSnap.id : (navItems[0]?.id ?? null);

  // 切 Thread 时把计数基线对齐到新目录（ref 写在 effect 里，不触发渲染）。
  // 本实例跨 thread 常驻，跟随态按 thread 隔离：回默认 true，否则上个 thread 的上翻松手会漏到新 thread。
  useEffect(() => {
    prevCountRef.current = navItems.length;
    followingRef.current = true;
    jumpPinRef.current = null;
    settleAbortRef.current?.();
    settleAbortRef.current = null;
    // 切 Thread 后距底未知（恢复位未定）：先置阈值外，恢复/滚动量测会刷新 lastGap，
    // 防恢复到历史中间时被新段拽到底；自己发送走广播重置。
    followingRef.lastGap = FOLLOW_GAP + 1;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [thread?.id]);

  // 回到底部钮按 gap 重算（阈值与跟随共用 shouldShowBackToBottom）：rAF 节流滚动回调；
  // 另观察流内容与滚动视口尺寸，切 Thread/流式新段/改窗都会改 gap，不重算会残留上一态。
  useEffect(() => {
    const tid = thread?.id ?? "";
    const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
    const content = wrapRef.current;
    if (!scroller || !content || !tid) return;
    let raf = 0;
    const measure = () => {
      const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
      const show = shouldShowBackToBottom(gap);
      setBackSnap((prev) => (prev.tid === tid && prev.show === show ? prev : { tid, show }));
    };
    const schedule = () => {
      if (raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        measure();
      });
    };
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(schedule) : null;
    ro?.observe(scroller);
    ro?.observe(content);
    scroller.addEventListener("scroll", schedule, { passive: true });
    // 挂载/切 Thread 的初次量测也走 rAF：effect 体内不直接 setState（set-state-in-effect）。
    schedule();
    return () => {
      scroller.removeEventListener("scroll", schedule);
      ro?.disconnect();
      if (raf) cancelAnimationFrame(raf);
    };
  }, [thread?.id]);

  // 新 user 段进来（items 变长）且贴底时自动跟到新段，否则不抢滚。贴底双闸：following 状态机
  // 排除「刚上滚还没滚远」；gap<=FOLLOW_GAP 排除「被 useScrollMemory 恢复到历史中间」——
  // 缺任一闸都会把刚翻上/恢复位的用户拽到底。
  useEffect(() => {
    if (navItems.length > prevCountRef.current) {
      if (!isScrollRestoring()) {
        const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
        // 闸用 append 前的 lastGap：append 后实时 gap 已被新段高度撑大，
        // 用它判贴底会让发送后跟随被自己挡住（须手动滚到底）。
        if (scroller && followingRef.current && followingRef.lastGap <= FOLLOW_GAP) {
          scroller.scrollTop = scroller.scrollHeight;
          followingRef.lastGap = 0;
          // content-visibility 段高估算落定后再补一帧贴底，防估算差留缝。
          requestAnimationFrame(() => {
            if (followingRef.current) scroller.scrollTop = scroller.scrollHeight;
          });
        }
      }
    }
    prevCountRef.current = navItems.length;
  }, [navItems, followingRef]);

  // active 跟随阅读位置，顺手把目录竖向带收在尾输入块之上。
  // 旧口径（IntersectionObserver 只记进出观测带那一刻的 boundingClientRect、只认视口顶 30% 带里
  // 最靠上那段）会两面失真：滚动中带内段的 rect 不刷新（结果取决于入带顺序），且高亮要到上一段
  // 底缘离开视口顶才翻——读着下一段了高亮还挂在上一段。改为量各段现位，阅读线（滚区视口上 1/3）
  // 跨到哪段高亮哪段（pickActiveNavId）。尾输入块贴流尾且有 40vh 留白，往往吃掉下半屏，
  // 目录按整屏居中会被它压住（展开面板尤甚）→ 带上限按尾输入块高度留白（见 navRailBand：
  // 只吃高度、不吃它的视口位置，否则带会每滚一帧都变、把 fixed 目录拖着一起滚）。
  useEffect(() => {
    if (navItems.length === 0) return;
    const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
    if (!scroller) return;
    const tid = thread?.id ?? "";
    const tail = wrapRef.current?.querySelector(".tail-input") as HTMLElement | null;
    let raf = 0;
    const measure = () => {
      const box = scroller.getBoundingClientRect();
      const line = box.top + readingLineOffset(box.height);
      const segRects: NavSegRect[] = [];
      for (const it of navItems) {
        const el = document.getElementById(it.id);
        if (!el) continue;
        const r = el.getBoundingClientRect();
        segRects.push({ id: it.id, top: r.top, bottom: r.bottom });
      }
      // 滚到底看的就是最新那条：末段常常撑不到阅读线（刚发送、回答还没落盘进 seg 时只有用户气泡），
      // 不特判就会一直亮上一条 prompt。
      const active = pickActiveNavId(segRects, line, atScrollBottom(scroller.scrollTop, scroller.scrollHeight, scroller.clientHeight));
      if (active !== null && jumpPinRef.current === null) {
        setActiveSnap((prev) => (prev.tid === tid && prev.id === active ? prev : { tid, id: active }));
      }
      const nav = navRef.current;
      if (nav) {
        // 余量 = 尾输入块高 + 它底缘到内容底的留白（.scroll 的 pb-5 等；滚到底时它就顶在视口底往上这个数）。
        // 几何量与滚动无关：两个 rect 随滚动等量平移，差值恒定。
        let reserve: number | null = null;
        if (tail) {
          const tr = tail.getBoundingClientRect();
          const contentBottom = box.top + scroller.scrollHeight - scroller.scrollTop;
          reserve = tr.height + Math.max(0, contentBottom - tr.bottom);
        }
        const band = navRailBand(box, reserve);
        const top = `${Math.round(band.top)}px`;
        // 空带判定与 maxHeight 共用同一个取整值：band.height 是浮点（两侧 rect 都带小数），
        // 0 < h < 0.5 会被取整成 0px（看不见）却判成非空——正是要修的「看不见但仍在 Tab 序」。
        const h = Math.max(0, Math.round(band.height));
        const maxHeight = `${h}px`;
        // 空带（草稿长到把尾输入顶到视口顶）时目录不可见，但 maxHeight:0 只是看不见——按钮仍在
        // Tab 序里可被聚焦（还会展开一个看不见的面板），故连 visibility 一起置隐。
        const visibility = h === 0 ? "hidden" : "";
        // 值没变就不写：滚动帧里带是常量，别每帧碰 style 引来无谓的重算。
        if (nav.style.top !== top) nav.style.top = top;
        if (nav.style.maxHeight !== maxHeight) nav.style.maxHeight = maxHeight;
        if (nav.style.visibility !== visibility) nav.style.visibility = visibility;
      }
    };
    const schedule = () => {
      if (raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        measure();
      });
    };
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(schedule) : null;
    ro?.observe(scroller);
    // 尾输入块变高（草稿增行/插图片）会把它的上缘抬上来，带也要跟着收。
    if (tail) ro?.observe(tail);
    scroller.addEventListener("scroll", schedule, { passive: true });
    // 首帧量测同样走 rAF：effect 体内不直接 setState（set-state-in-effect）。
    schedule();
    return () => {
      scroller.removeEventListener("scroll", schedule);
      ro?.disconnect();
      if (raf) cancelAnimationFrame(raf);
    };
  }, [thread?.id, navItems]);

  const handleJump = useCallback(
    (id: string) => {
      setActiveSnap({ tid: thread?.id ?? "", id });
      // reduced-motion 时不做平滑滚动，跳目标即瞬时定位。
      const behavior: ScrollBehavior = window.matchMedia("(prefers-reduced-motion: reduce)").matches
        ? "auto"
        : "smooth";
      const el = document.getElementById(id);
      const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
      if (!el || !scroller) return;
      // 落点按阅读线定：短段撑不到阅读线的会被相邻段抢走高亮，故让它底缘刚越过阅读线。
      const box = scroller.getBoundingClientRect();
      const target = el.getBoundingClientRect();
      const landTop = navJumpOffset(target.height, readingLineOffset(box.height));
      const dest = scroller.scrollTop + (target.top - box.top) - landTop;
      // 连点两项：先停掉上一趟的落点校正循环，否则它落定后会用旧目标把 scrollTop 拽回去。
      settleAbortRef.current?.();
      settleAbortRef.current = null;
      jumpPinRef.current = id;
      scroller.scrollTo({ top: Math.max(0, dest), behavior });
      // 只解自己那枚钉：连点两项时前一趟的 onDone 不能把后一趟刚钉上的高亮放掉。
      const releasePin = () => {
        if (jumpPinRef.current !== id) return;
        jumpPinRef.current = null;
        settleAbortRef.current = null;
      };
      if (id.startsWith("seg-")) settleAbortRef.current = settleJumpTarget(scroller, el, landTop, releasePin);
      else releasePin();
    },
    [thread?.id],
  );

  const handleBackToBottom = useCallback(() => {
    const scroller = wrapRef.current?.closest(".scroll") as HTMLElement | null;
    if (!scroller) return;
    // 光滚回去不够：恢复跟随态，否则新消息仍被 following=false 挡在自动跟随之外。
    followingRef.current = true;
    // reduced-motion 下不滑：直接跳到底（与 handleJump 同口径）。
    const behavior: ScrollBehavior = window.matchMedia("(prefers-reduced-motion: reduce)").matches
      ? "auto"
      : "smooth";
    scroller.scrollTo({ top: scroller.scrollHeight, behavior });
  }, [followingRef]);

  const reveal = useCallback((anchor: QuoteAnchor): RevealResult => revealCommentSource(anchor), []);

  // 未挂载段的回源重试统一留在 BlockStream：窄屏浮卡/边注栏下锚未必已挂载，
  // 从 label 跳评论仍要能 pin 段并精确定位。
  const pendingRevealRef = useRef<QuoteAnchor | null>(null);
  useEffect(() => {
    const pending = pendingRevealRef.current;
    if (!pending) return;
    pendingRevealRef.current = null;
    const res = reveal(pending);
    if (res === "pending") pendingRevealRef.current = pending;
    else if (res === "missing") showToast(t("未找到被引原文"), "error");
  }, [msgs.length, reveal, t]);

  const jumpToComment = useCallback((id: string) => {
    const list = comments?.comments;
    const c = list?.find((x) => x.id === id);
    if (!c) {
      showToast(t("评论已不存在或已删除"), "error");
      return;
    }
    comments?.setActiveId(id);
    pendingRevealRef.current = c.anchor;
    const res = reveal(c.anchor);
    if (res !== "pending") {
      pendingRevealRef.current = null;
      if (res === "missing") {
        // 锚在未加载的更早分页里：逐页懒加载再重试定位，不跳空白（上限防死循环）。
        void (async () => {
          for (let i = 0; i < 50; i++) {
            if (!(await loadEarlier())) break;
            await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
            if (reveal(c.anchor) !== "missing") return;
          }
          showToast(t("未找到被引原文"), "error");
        })();
      }
    }
  }, [comments, reveal, t, loadEarlier]);

  const commentsCtx = useMemo<CommentsContextValue | null>(
    () => (comments ? { ...comments, reveal, jumpToComment } : null),
    [comments, reveal, jumpToComment],
  );

  if (!thread) return (<div className={stream.streamEmpty}><TreeGrove label={t("像素小树林")} /><p>{t("左侧选择一个 Thread 查看块流")}</p></div>);

  // 流式尾块挂载门控收敛到 utils/visible.shouldShowLive（唯一口径）：
  // running 恒挂；非 running 只有可见增量才挂（状态滞后兜底），纯空白不挂，
  // 防闲置Thread 靠 "\n" 残留常驻幽灵小树林。
  // 终态幽灵第二道门：门控通过后若 live 已被历史末尾 assistant 收录（全量先回、live 晚清的竞态窗），
  // 同样不挂 LiveMarkdown，防双影 + 树林/格言残留。
  const gatedLive = shouldShowLive(thread?.status, live);
  const showLive = gatedLive && !isLiveDuplicateOfHistory(thread, live);

  // 切 Thread 补拉指示：底部小树林（与流式期同款动画）。目标 Thread running 且流式尾块在场时
  // 底部已有树林，不再叠第二份；非 running / 无尾块时才补这一份，拉到全量即收。
  const showSwitching = switching && !showLive;

  // Super Tree 专属皮肤：树冠横幅 + 空状态自我介绍（汇报块 MVP 走 assistant markdown，不新增块类型）。
  // 空状态只认全量已拉回的真空（messages=[]）；摘要态 undefined 是未加载，不抢先自我介绍。
  const isSuper = isSuperThread(thread);
  const showSuperEmpty = isSuper && thread.messages !== undefined && thread.messages.length === 0;

  return (
    <CommentsContext.Provider value={commentsCtx}>
    <div className={stream.streamWithNav} ref={wrapRef}>
      <div className={stream.stream}>
        {isSuper && (
          <div className={stream.superBanner}>
            <TreeGrove static label={t("Super Tree 树冠")} />
          </div>
        )}
        {/* 回父常驻小入口置标题区：流尾同款入口保留（出口须在读完处），这里补阅读起点一步可达。 */}
        {parentThread && (
          <button
            type="button"
            className={`${stream.parentThreadBack} ${stream.parentThreadBackTop}`}
            onClick={() => onOpenThread(parentThread.id)}
            title={parentThread.title
              ? t("回到父 Thread：{title}", { title: parentThread.title })
              : t("回到父 Thread（{id}）", { id: parentThread.id })}
          >
            <Icon name="arrow-left" /> {t("父 Thread")}
          </button>
        )}
        <div className={stream.streamTitleRow}>
          <h1 className={stream.streamTitle}>{thread.title || (isSuper ? "Super Tree" : thread.id)}</h1>
          {unresolvedComments > 0 && (
            <button
              type="button"
              className={stream.commentsEntry}
              onClick={() => setCommentsDrawerOpen(true)}
              aria-label={t("批注 {count}", { count: unresolvedComments })}
            >
              {t("批注 {count}", { count: unresolvedComments })}
            </button>
          )}
        </div>
        {subSummary && subSummary.running + subSummary.failed > 0 && (
          <div className={stream.subSummary}>
            {t("子任务 运行中 {running} · 失败 {failed}", { running: subSummary.running, failed: subSummary.failed })}
          </div>
        )}
        {showSuperEmpty && (
          <div className={shell.brandHero}>
            <span className={shell.brandEmptyTree}><PixelTree kind="oak" scale={3} /></span>
            <p className={shell.brandHeroSlogan}>{t("我是 Super Tree，这片森林的总管")}</p>
            <p className={shell.brandHeroSub}>
              {t("我不绑任何 Branch：所有 Branch 的进度我都看得见，也能替你派活、催办、汇总回报。")}
            </p>
            <ol className={shell.brandHeroSteps}>
              <li>{t("「汇总一下每个 Branch 的进展」")}</li>
              <li>{t("「把这个需求派给合适的 Branch 去做」")}</li>
              <li>{t("「谁卡住了？帮我催一下并回报」")}</li>
            </ol>
          </div>
        )}
        {/* Super 无 Branch 归属，分叉无处落（fork 继承 Branch），不给分叉入口 */}
        {hasEarlier && (
          <button
            type="button"
            className={stream.loadEarlier}
            disabled={loadingEarlier}
            onClick={() => void loadEarlier()}
          >
            {loadingEarlier ? t("加载中…") : t("加载更早的消息")}
          </button>
        )}
        <ThreadHistory thread={thread} segs={segs} childrenById={childrenById} onOpenThread={onOpenThread} onFork={isSuper ? undefined : onFork} onAnswerAsk={onAnswerAsk} />
        <QuoteSourceHighlight messages={msgs} revision={msgs.length} />
        {showLive && (
          <LiveMarkdown key={liveKey(thread.id)} live={live} />
        )}
        {/* 排队中的转向气泡排在流式尾块之后、输入之前：drain 落盘后原位变正式 user 消息。 */}
        <PendingSteerBubbles threadId={thread.id} pending={thread.pendingSteer} />
        {showSwitching && (
          <div className={stream.switchLoading} role="status" aria-label={t("加载中")}>
            <TreeGrove />
            <span className={stream.switchLoadingText}>{t("加载中… · 要想富，先撸树")}</span>
          </div>
        )}
        {/* 回父快捷置底：SubThread 视图指回父 Thread 的入口（不必回侧栏找父行，折叠/移动端抽屉尤甚）；
            放流尾而非标题上方——阅读从最底部读起、终态 Summary 在尾部，出口须在读完处（LiveMarkdown 之后、TailInput 之前）。 */}
        {parentThread && (
          <button
            type="button"
            className={`${stream.parentThreadBack} ${stream.parentThreadBackBottom}`}
            onClick={() => onOpenThread(parentThread.id)}
            title={parentThread.title
              ? t("回到父 Thread：{title}", { title: parentThread.title })
              : t("回到父 Thread（{id}）", { id: parentThread.id })}
            aria-label={t("回到父 Thread")}
          >
            <Icon name="arrow-left" />
            <span className={stream.parentThreadBackText}>
              {parentThread.title
                ? t("回到父 Thread：{title}", { title: parentThread.title })
                : t("回到父 Thread")}
            </span>
          </button>
        )}
        {/* Branch Branch 无 loop 不显示输入；此处 thread 恒为非 Branch（Thread/SubThread），故恒显示。 */}
        {/* 后端草稿兜底刷新/重启：key 跟 thread 走，切 Thread 重挂装内存或后端草稿。 */}
        <TailInput key={tailKey(thread.id)} threadId={thread.id} sending={sending} running={thread.status === "running"} onSend={onSend} initialDraft={thread.draft} autoFocus={autoFocusThread} onAutoFocused={onAutoFocused} paused={paused} resuming={resuming} onResume={onResume} />
      </div>
      {/* 回到底部钮：零高 sticky dock 贴 .scroll 视口底右（随主区列宽/底栏自动让位，
          不占滚动高度故不改 gap 口径）；贴底时按 gap 卸载，不留在 Tab 序里。 */}
      {showBackToBottom && (
        <div className={stream.backToBottomDock}>
          <button
            type="button"
            className={stream.backToBottom}
            aria-label={t("回到最新消息")}
            title={t("回到底部并恢复自动跟随新消息")}
            onClick={handleBackToBottom}
          >
            <Icon name="arrow-down" size={16} />
            {t("回到底部")}
          </button>
        </div>
      )}
      <MessageNav items={navItems} activeId={activeId} onJump={handleJump} navRef={navRef} />
      <CommentsRail threadId={thread.id} winRevision={msgs.length} wrapRef={wrapRef} />
      {commentsDrawerOpen && (
        <CommentsDrawer threadId={thread.id} onClose={() => setCommentsDrawerOpen(false)} />
      )}
      {/* 选区评论浮层：只认本流区（wrapRef）内历史正文的选区；「发送」直接走 onSend（与终端同口径）。 */}
      {/* key 跟 thread 走：切 Thread 重挂把面板/选区快照整份丢掉（不靠 effect 里 setState 清零）。 */}
      <SelectionQuote key={thread.id} threadId={thread.id} containerRef={wrapRef} onSend={onSend} />
    </div>
    </CommentsContext.Provider>
  );
}
