import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CommentInfo, QuoteAnchor } from "../types";
import type { PromptBlock, PromptQuote } from "../api/client";
import { log } from "../log";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { quoteExcerpt } from "./quoteText";
import { insertQuoteIntoThread } from "./tailInsert";
import { QUOTE_HOST_SELECTOR, captureQuoteAnchor, setPendingQuoteHighlight } from "./quoteAnchor";
import { useCommentsContext } from "./CommentsContext";
import { useT } from "../i18n";
import streamStyles from "./stream.module.css";

// 消息流选区浮层：在历史正文（助手回答 / 用户发言）里选中原文 → 弹出评论编辑框
// （引用预览 + 评论文本框 + 插入/存为评论/发送三钮）。
//  - 存为评论：以 captureQuoteAnchor 的锚 + visible.quote 做摘录 + 输入文本做正文，
//    落后端 comments.json 并经 SSE 同步边注栏（新评论设为 active）；
//  - 插入：把「引用前文 + 评论」特殊块追加进尾输入草稿（已有草稿原样保留，光标落到块后）；
//  - 发送：立即作为一条独立 user 消息发出（编辑器里的草稿不动，是暂存草稿，与发送两码事）。
// 高亮：面板打开期间用 CSS Custom Highlight 即时标出选区；发送后由落盘锚在历史里持久高亮。
// 面板带 tid 快照存（与 TailInput 的 cmdsSnap 同口径）：切 thread 后旧面板只在渲染期派生失效，
// 不在 effect 里同步清零，绝不串到新 thread。
interface Panel {
  tid: string;
  quote: string;
  anchor: QuoteAnchor;
  x: number;
  y: number;
}

// 面板未挂载时的估算尺寸（挂载后按真实 offsetWidth/Height 再校一次）。
const PANEL_EST_W = 340;
const PANEL_EST_H = 150;
const MARGIN = 8;
const GAP = 8;
// 提示文案按平台切：代码同时支持 ⌘↵ 与 Ctrl+Enter，文案只写本机那套。
const MAC_LIKE = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);

// 选区末端的矩形（多行选区取最后一个 client rect）：面板贴在选区落点处，跨行长选区不会把面板推很远。
function endRect(range: Range): DOMRect | null {
  const rects = range.getClientRects();
  if (rects.length > 0) return rects[rects.length - 1];
  const r = range.getBoundingClientRect();
  return r.width === 0 && r.height === 0 ? null : r;
}

export default function SelectionQuote({
  threadId,
  containerRef,
  onSend,
}: {
  threadId: string;
  containerRef: { current: HTMLElement | null };
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
}) {
  const t = useT();
  const [panel, setPanel] = useState<Panel | null>(null);
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const panelRef = useRef<HTMLDivElement | null>(null);
  // 面板代次：每次开/关都 +1。发送在途被 Esc 关掉或选区换成新面板后，旧请求落地时据此
  // 判断「这个面板还在不在」，不在就不再动 panel/comment/busy（否则会误关新面板）。
  const genRef = useRef(0);
  // 面板打开前谁拿着焦点：关面板时若焦点还在面板里就还回去（键盘用户不丢位置）。
  const prevFocusRef = useRef<HTMLElement | null>(null);
  // 选区克隆：面板打开后浏览器选区会因点进 textarea 塌陷，位置/即时高亮都靠这一份。
  const rangeRef = useRef<Range | null>(null);
  // 用户主动关掉面板时留在页面上的那份选区（Esc / 点外部 / 已提交）。面板不再自动聚焦，
  // 选区不会被收掉，滚动/改窗的 schedule 又走到 update()，没这个判据面板会自己弹回来。
  // 新的 pointerdown 或新的选区都会清掉它（重新比划一次就该能再弹）。
  const dismissedRef = useRef<Range | null>(null);
  // 面板是否打开（事件回调里要同步读，不能靠 state 闭包）。
  const openRef = useRef(false);
  // 指针是否还按着（拖选途中不弹面板，否则抢焦点会把选区打断）。
  const pointerDownRef = useRef(false);
  // 选区落定定时器（键盘 shift+方向连续扩选时连续重置，停手才判一次）。
  const selTimerRef = useRef<number | null>(null);
  const rafRef = useRef<number | null>(null);
  const placeRef = useRef<(() => void) | null>(null);
  const onSendRef = useRef(onSend);
  const commentsCtx = useCommentsContext();
  const createCommentRef = useRef(commentsCtx?.create);
  const setActiveCommentRef = useRef(commentsCtx?.setActiveId);

  useLayoutEffect(() => {
    onSendRef.current = onSend;
    createCommentRef.current = commentsCtx?.create;
    setActiveCommentRef.current = commentsCtx?.setActiveId;
  }, [onSend, commentsCtx]);

  const visible = panel !== null && panel.tid === threadId ? panel : null;
  // 布尔化的「面板开着」：事件监听/重排的 effect 依赖它而不是 panel 对象，否则每次坐标微调
  // （滚动/改窗）都会重挂监听、重跑副作用。
  const open = visible !== null;

  useLayoutEffect(() => {
    openRef.current = open;
  }, [open]);

  const close = useCallback(() => {
    genRef.current += 1;
    dismissedRef.current = rangeRef.current?.cloneRange() ?? null;
    rangeRef.current = null;
    setPendingQuoteHighlight(null);
    setPanel(null);
    setComment("");
    setBusy(false);
    // 焦点只还回「打开面板前那个元素」，且仅当焦点还在面板里（插入路径已把焦点交给尾输入，
    // 那时不能抢回来）。
    const el = panelRef.current;
    const active = document.activeElement;
    const prev = prevFocusRef.current;
    prevFocusRef.current = null;
    if (prev && prev !== document.body && prev.isConnected && el && active instanceof Node && el.contains(active)) {
      prev.focus({ preventScroll: true });
    }
    // 不清 DOM 选区：「插入」路径的收尾是 editor.commands.focus("end")，此处再
    // removeAllRanges 会让 PM 的 onSelectionChange 读到空选区把光标抹掉（旧浮条注释里踩过的坑）。
    // 面板不自动抢焦点，所以关掉后选区多半还在：update() 里 open=false 时若立即重判会又弹回来，
    // 靠 selectionchange 只在选区真的再变化时才触发（关面板本身不发 selectionchange）。
  }, []);

  useEffect(() => {
    rangeRef.current = null;
    setPendingQuoteHighlight(null);
    pointerDownRef.current = false;

    // 定位：以选区末端的矩形为锚，优先贴其下方，放不下翻上方，横向钳入视口。
    const place = () => {
      const range = rangeRef.current;
      if (!range) return;
      const rect = endRect(range);
      if (!rect) return;
      const el = panelRef.current;
      const w = el?.offsetWidth || PANEL_EST_W;
      const h = el?.offsetHeight || PANEL_EST_H;
      const maxX = Math.max(MARGIN, window.innerWidth - w - MARGIN);
      const maxY = Math.max(MARGIN, window.innerHeight - h - MARGIN);
      const x = Math.min(Math.max(rect.left, MARGIN), maxX);
      let y = rect.bottom + GAP;
      if (y + h > window.innerHeight - MARGIN) y = rect.top - h - GAP;
      y = Math.min(Math.max(y, MARGIN), maxY);
      setPanel((prev) => (prev && (prev.x !== x || prev.y !== y) ? { ...prev, x, y } : prev));
    };

    const update = () => {
      // 面板打开期间冻结选区感知：选区塌陷/移动都由面板自己管，不被 selectionchange 收掉。
      if (openRef.current) return;
      // 拖选途中（指针还按着）不弹面板：面板贴在半个词的选区上会乱跳，等松手（pointerup/mouseup）再判。
      if (pointerDownRef.current) return;
      const container = containerRef.current;
      const sel = window.getSelection();
      if (!container || !sel || sel.rangeCount === 0 || sel.isCollapsed || sel.toString().trim() === "") return;
      const range = sel.getRangeAt(0);
      if (!container.contains(range.startContainer) || !container.contains(range.endContainer)) return;
      const d = dismissedRef.current;
      if (
        d &&
        d.startContainer.isConnected &&
        range.compareBoundaryPoints(Range.START_TO_START, d) === 0 &&
        range.compareBoundaryPoints(Range.END_TO_END, d) === 0
      ) {
        return; // 还是刚被关掉的那份选区：不弹回来
      }
      const elOf = (n: Node) => (n.nodeType === Node.ELEMENT_NODE ? (n as Element) : n.parentElement);
      // 可评论范围只认历史正文：助手回答（.md-body）/ 用户发言（.user-text），且选区两端在同一个容器里
      //（跨容器选区没有唯一源块，锚无从落）。流式 live（.live-plain）不算：文本还在长、segKey 尚未产生；
      // 压缩摘要卡（.compact-history）也不算：它不是谁的原话。
      const host = elOf(range.startContainer)?.closest(QUOTE_HOST_SELECTOR) ?? null;
      if (!host || !host.contains(range.endContainer)) return;
      if (host.closest(`.${streamStyles.livePlain}`) || host.closest(`.${streamStyles.compactHistory}`)) return;
      const quote = quoteExcerpt(sel.toString());
      if (quote === "") return;
      const anchor = captureQuoteAnchor(range, host);
      if (!anchor) return;
      genRef.current += 1;
      dismissedRef.current = null;
      prevFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      rangeRef.current = range.cloneRange();
      setPendingQuoteHighlight(rangeRef.current);
      setComment("");
      setBusy(false);
      setPanel({ tid: threadId, quote, anchor, x: 0, y: 0 });
      // 面板刚 setPanel 还没挂载，这里先按估算尺寸放置；挂载后 layoutEffect 按真实尺寸再校一次。
      place();
    };

    const schedule = () => {
      if (rafRef.current !== null) return;
      rafRef.current = window.requestAnimationFrame(() => {
        rafRef.current = null;
        // 面板开着时滚动/改窗只重排位置，不重新判定选区（选区已经塌陷）。
        if (openRef.current) place();
        else update();
      });
    };

    // 选区落定才弹（键盘 shift+方向连续扩选时每条 selectionchange 都重置定时器，松手后弹一次）；
    // 指针路径另有 mouseup/touchend 的 schedule 快速兜底。
    const onSelChange = () => {
      if (openRef.current) return;
      if (selTimerRef.current !== null) window.clearTimeout(selTimerRef.current);
      selTimerRef.current = window.setTimeout(() => {
        selTimerRef.current = null;
        update();
      }, 160);
    };
    const onPointerDown = () => {
      pointerDownRef.current = true;
      dismissedRef.current = null;
    };
    // 抬起/失焦都要复位：拖选拖出窗口外松手时 pointerup 未必落在文档里，
    // 不复位会让 pointerDownRef 永远为 true → 之后选区怎么选都不弹面板（功能像随机失效）。
    const onPointerUp = () => {
      pointerDownRef.current = false;
    };
    const onBlur = () => {
      pointerDownRef.current = false;
    };
    placeRef.current = place;

    document.addEventListener("selectionchange", onSelChange);
    document.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("pointerup", onPointerUp, true);
    window.addEventListener("pointercancel", onPointerUp, true);
    window.addEventListener("blur", onBlur);
    document.addEventListener("mouseup", schedule);
    document.addEventListener("touchend", schedule);
    window.addEventListener("scroll", schedule, true);
    window.addEventListener("resize", schedule);
    return () => {
      document.removeEventListener("selectionchange", onSelChange);
      document.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("pointerup", onPointerUp, true);
      window.removeEventListener("pointercancel", onPointerUp, true);
      window.removeEventListener("blur", onBlur);
      document.removeEventListener("mouseup", schedule);
      document.removeEventListener("touchend", schedule);
      window.removeEventListener("scroll", schedule, true);
      window.removeEventListener("resize", schedule);
      if (rafRef.current !== null) window.cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
      if (selTimerRef.current !== null) window.clearTimeout(selTimerRef.current);
      selTimerRef.current = null;
      placeRef.current = null;
      rangeRef.current = null;
      pointerDownRef.current = false;
      setPendingQuoteHighlight(null);
    };
  }, [threadId, containerRef]);

  // 面板挂载后按真实尺寸重排一次：估算尺寸与实际宽度差几十像素时面板会偏离选区。
  useLayoutEffect(() => {
    if (open) placeRef.current?.();
  }, [open]);

  // 面板开着时的退出：Esc 关（IME 组字豁免走 useEscapeKey 捕获 + 停传播）、点面板外关（点面板内不关）。
  // 不自动聚焦文本框：一聚焦 DOM 选区就塌陷，「选中 → ⌘C 复制原文」立刻失效
  //（旧浮条用 preventDefault 专门保过选区）。评论由用户点文本框再写。
  useEscapeKey(open, close, { capture: true, stopPropagation: true });
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      const el = panelRef.current;
      if (el && e.target instanceof Node && el.contains(e.target)) return;
      close();
    };
    document.addEventListener("pointerdown", onDown, true);
    return () => document.removeEventListener("pointerdown", onDown, true);
  }, [open, close]);

  // 空评论不允许：插入/发送都要求评论非空（后端也兜 400）。
  const canSubmit = visible !== null && comment.trim() !== "" && !busy;

  const payload = (commentId?: string): PromptQuote | null => {
    if (!visible || comment.trim() === "") return null;
    return {
      text: visible.quote,
      comment: comment.trim(),
      ...(commentId ? { commentId } : {}),
      anchor: visible.anchor,
    };
  };

  // 插入/发送都先落边注评论拿 id，再让引用块关联该评论（错误 toast 已由 useComments 弹）。
  // create 失败：插入保持面板打开可重试（不往草稿塞失联块）；发送退回无 commentId 的旧引用块（不阻断发送）。
  const createForQuote = async (p: PromptQuote): Promise<string | undefined> => {
    const create = createCommentRef.current;
    if (!create || !p.anchor) return undefined;
    try {
      const created = await create({ anchor: p.anchor, excerpt: p.text, body: p.comment });
      return created?.id;
    } catch (e) {
      log.warn("quote.comment_threw", "引用评论创建回调异常 thread=" + threadId, e);
      return undefined;
    }
  };

  const doInsert = async () => {
    const p = payload();
    if (!p || busy) return;
    const gen = genRef.current;
    setBusy(true);
    const commentId = await createForQuote(p);
    if (genRef.current !== gen) return;
    setBusy(false);
    // create 失败（无 commentsCtx 或后端拒绝）保持面板打开，不往草稿塞失联引用块。
    if (commentsCtx && !commentId) return;
    insertQuoteIntoThread(threadId, commentId ? { ...p, commentId } : p);
    close();
  };

  const doSend = async () => {
    const p = payload();
    if (!p || busy) return;
    const gen = genRef.current;
    setBusy(true);
    const commentId = await createForQuote(p);
    if (genRef.current !== gen) return;
    const finalQuote: PromptQuote = commentId ? { ...p, commentId } : p;
    let ok = false;
    try {
      ok = await onSendRef.current([{ kind: "quote", quote: finalQuote }]);
    } catch (e) {
      log.warn("quote.send_threw", "引用评论发送回调异常 thread=" + threadId, e);
      ok = false;
    }
    if (genRef.current !== gen) {
      // 在途期间面板已被 Esc/外部点击关掉或被新选区换掉：绝不再动现在的 panel/comment/busy
      //（否则会误关用户新开的面板）。这属于用户主动放弃，失败也不再往草稿塞旧引用，只留日志。
      if (!ok) log.warn("quote.send_orphaned", "引用评论在途取消且发送失败 thread=" + threadId);
      return;
    }
    // 发送失败回落草稿：评论不丢（与终端选中文本发送失败回落同口径）。
    if (!ok) insertQuoteIntoThread(threadId, finalQuote);
    close();
  };

  const doSaveComment = async () => {
    const p = payload();
    const create = createCommentRef.current;
    if (!p || !p.anchor || busy || !create) return;
    const gen = genRef.current;
    setBusy(true);
    let created: CommentInfo | null = null;
    try {
      created = await create({ anchor: p.anchor, excerpt: p.text, body: p.comment });
    } catch (e) {
      log.warn("quote.comment_threw", "保存边注评论回调异常 thread=" + threadId, e);
    }
    if (genRef.current !== gen) return;
    setBusy(false);
    if (created) {
      setActiveCommentRef.current?.(created.id);
      close();
    }
  };

  if (!visible) return null;

  return (
    <div
      className={streamStyles.selQuotePanel}
      ref={panelRef}
      style={{ left: visible.x, top: visible.y }}
      role="dialog"
      aria-label={t("评论选中的前文")}
    >
      <div className={streamStyles.selQuotePreview} title={visible.quote}>
        {visible.quote}
      </div>
      <textarea
        className={streamStyles.selQuoteInput}
        placeholder={t("写下你的评论…（必填）")}
        aria-label={t("评论内容")}
        rows={2}
        value={comment}
        onChange={(e) => setComment(e.target.value)}
        onKeyDown={(e) => {
          // 输入法候选期的回车是确认候选（半成品拼音），不能当发送。
          if (e.nativeEvent.isComposing) return;
          if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
            e.preventDefault();
            void doSend();
          }
        }}
      />
      <div className={streamStyles.selQuoteActions}>
        <span className={streamStyles.selQuoteHint}>{t("Esc 取消 · {shortcut} 发送", { shortcut: MAC_LIKE ? "⌘↵" : "Ctrl+Enter" })}</span>
        <button type="button" className={streamStyles.selQuoteBtn} disabled={!canSubmit} onClick={() => void doInsert()}>
          {t("插入")}
        </button>
        <button type="button" className={streamStyles.selQuoteBtn} disabled={!canSubmit || !commentsCtx} onClick={() => void doSaveComment()}>
          {busy ? t("保存中…") : t("存为评论")}
        </button>
        <button type="button" className={`${streamStyles.selQuoteBtn} ${streamStyles.selQuoteBtnPrimary}`} disabled={!canSubmit} onClick={() => void doSend()}>
          {busy ? t("发送中…") : t("发送")}
        </button>
      </div>
    </div>
  );
}
