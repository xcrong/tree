import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { quoteText } from "./quoteText";
import { insertIntoThread } from "./tailInsert";

// 消息流选区浮条：在 .stream-with-nav 里选中原文 → 选区上方（放不下翻下方）出现「引用追问」，
// 点击把原文以 blockquote 追加进尾输入并聚焦末尾。无有效选区不渲染任何 DOM。
// bar 带 tid 快照存（与 TailInput 的 cmdsSnap 同口径）：切 thread 后旧选区的浮条只在渲染期
// 派生失效，不在 effect 里同步清零，文本快照也在清理里作废，绝不串到新 thread。
interface BarPos {
  tid: string;
  x: number;
  y: number;
}

export default function SelectionQuote({
  threadId,
  containerRef,
}: {
  threadId: string;
  containerRef: { current: HTMLElement | null };
}) {
  const [bar, setBar] = useState<BarPos | null>(null);
  const barRef = useRef<HTMLDivElement | null>(null);
  // 选中原文快照：点浮条时焦点/选区可能已被按下动作收起，快照才是当时选到的文字。
  const textRef = useRef("");
  const anchorRef = useRef<{ top: number; bottom: number; left: number; width: number } | null>(null);
  // 正按在浮条上时（触屏点按会先把焦点挪到钮上、选区随之收起）：这期间的 selectionchange 先不处理，
  // 等 click（用快照执行）或指针取消/离开后恢复，避免浮条在 click 落地前就被收掉、或滚动起手误触发引用。
  const interactingRef = useRef(false);
  const rafRef = useRef<number | null>(null);
  const scheduleRef = useRef<(() => void) | null>(null);
  const placeRef = useRef<(() => void) | null>(null);

  const visible = bar !== null && bar.tid === threadId ? bar : null;

  useEffect(() => {
    textRef.current = "";
    anchorRef.current = null;
    interactingRef.current = false;

    const clear = () => {
      textRef.current = "";
      anchorRef.current = null;
      setBar(null);
    };

    // 定位：以选区矩形为锚居中于上方，上方放不下翻到下方，横向钳入视口（浮条未挂载时用估算尺寸，
    // 挂载后量测到真实尺寸，后续 selectionchange/scroll 重算即按真实尺寸钳位）。
    const place = () => {
      const a = anchorRef.current;
      if (!a) return;
      const bw = barRef.current?.offsetWidth || 168;
      const bh = barRef.current?.offsetHeight || 52;
      const margin = 8;
      const gap = 8;
      const maxX = Math.max(margin, window.innerWidth - bw - margin);
      const maxY = Math.max(margin, window.innerHeight - bh - margin);
      const x = Math.min(Math.max(a.left + a.width / 2 - bw / 2, margin), maxX);
      let y = a.top - bh - gap;
      if (y < margin) y = a.bottom + gap;
      y = Math.min(Math.max(y, margin), maxY);
      setBar((prev) => (prev && prev.tid === threadId && prev.x === x && prev.y === y ? prev : { tid: threadId, x, y }));
    };

    const update = () => {
      if (interactingRef.current) return;
      const container = containerRef.current;
      const sel = window.getSelection();
      if (!container || !sel || sel.rangeCount === 0 || sel.isCollapsed || sel.toString().trim() === "") {
        clear();
        return;
      }
      const range = sel.getRangeAt(0);
      // 起止容器都必须在流区内：跨界选区的公共祖先必然在流区外，一并挡掉；尾输入/表单控件内的选区是编辑行为，不出浮条。
      if (!container.contains(range.startContainer) || !container.contains(range.endContainer)) {
        clear();
        return;
      }
      const EXCLUDE = ".tail-input, input, textarea, button, select, [contenteditable='true']";
      const elOf = (n: Node) => (n.nodeType === Node.ELEMENT_NODE ? (n as Element) : n.parentElement);
      // 端点也要查：跨「消息 → 尾输入」的拖选公共祖先落在 .stream 上，只查公共祖先会放行，
      // 点一次引用就把用户自己还没发的草稿一起引进来（草稿里立刻多一份）。
      const hitExcluded = (n: Node) => !!elOf(n)?.closest(EXCLUDE);
      if (hitExcluded(range.startContainer) || hitExcluded(range.endContainer) || hitExcluded(range.commonAncestorContainer)) {
        clear();
        return;
      }
      const rect = range.getBoundingClientRect();
      if (rect.width === 0 && rect.height === 0) {
        clear();
        return;
      }
      textRef.current = sel.toString();
      anchorRef.current = { top: rect.top, bottom: rect.bottom, left: rect.left, width: rect.width };
      place();
    };

    const schedule = () => {
      if (rafRef.current !== null) return;
      rafRef.current = window.requestAnimationFrame(() => {
        rafRef.current = null;
        update();
      });
    };
    scheduleRef.current = schedule;
    placeRef.current = place;

    // 失焦兜底：按在浮条上又把指针挪出窗口松开时不会再有 pointerup/cancel，靠 blur 解开 interacting 守卫免得选区感知永久冻结。
    const onBlur = () => {
      interactingRef.current = false;
      schedule();
    };
    document.addEventListener("selectionchange", update);
    document.addEventListener("mouseup", schedule);
    document.addEventListener("touchend", schedule);
    window.addEventListener("scroll", schedule, true);
    window.addEventListener("resize", schedule);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("selectionchange", update);
      document.removeEventListener("mouseup", schedule);
      document.removeEventListener("touchend", schedule);
      window.removeEventListener("scroll", schedule, true);
      window.removeEventListener("resize", schedule);
      window.removeEventListener("blur", onBlur);
      if (rafRef.current !== null) window.cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
      scheduleRef.current = null;
      placeRef.current = null;
      textRef.current = "";
      anchorRef.current = null;
      interactingRef.current = false;
    };
  }, [threadId, containerRef]);

  // 浮条首次挂载前 place() 只能用估算尺寸（168/52）居中，挂载后按真实 offsetWidth/Height 再校一次：
  // 否则实际宽度与估算差一截时浮条会偏离选区几十像素，且在下次选区事件前不会自愈。
  useLayoutEffect(() => {
    if (visible) placeRef.current?.();
  }, [visible]);

  // 执行引用：优先用快照原文（按下后选区可能已收起），插入后清选区并隐藏浮条。
  // 先清空快照再走插入：click 路径若被重复触发也只有第一次生效，不会重复追加。
  const takeQuote = () => {
    const rawText = textRef.current || window.getSelection()?.toString() || "";
    if (rawText.trim() === "") {
      setBar(null);
      return;
    }
    textRef.current = "";
    interactingRef.current = false;
    const quoted = quoteText(rawText);
    // 清选区必须在插入之前：插入的收尾是 editor.commands.focus("end")，它会经 PM 的 selectionToDOM
    // 把 DOM 选区写到编辑器末尾；若之后再 removeAllRanges，PM 的 onSelectionChange 读到空选区
    // 会把 DOM 光标抹掉（state.selection 仍停在末尾但页面里没有光标，继续打字落点异常）。
    window.getSelection()?.removeAllRanges();
    if (quoted !== "") insertIntoThread(threadId, quoted);
    setBar(null);
  };

  // 指针取消/离开/抬起而没有落到 click（如从浮条上起手滚动）：延迟一拍恢复选区感知并重算，
  // 延迟保证正常 click（抬指后立即派发）先执行完、不会被这趟重算用已清的选区误收（此时本也无选区了）。
  const releaseInteract = () => {
    window.setTimeout(() => {
      interactingRef.current = false;
      scheduleRef.current?.();
    }, 80);
  };

  if (!visible) return null;

  return (
    <div className="sel-quote-bar" ref={barRef} style={{ left: visible.x, top: visible.y }}>
      <button
        type="button"
        className="sel-quote-btn"
        aria-label="引用选中文字追问"
        onPointerDown={() => {
          interactingRef.current = true;
        }}
        onMouseDown={(e) => {
          // 鼠标按下默认行为会把焦点挪走并收起选区，先挡掉保住快照对应的选区现场；click 照常派发。
          e.preventDefault();
          interactingRef.current = true;
        }}
        onPointerUp={releaseInteract}
        onPointerCancel={releaseInteract}
        onPointerLeave={releaseInteract}
        onClick={takeQuote}
      >
        引用追问
      </button>
    </div>
  );
}
