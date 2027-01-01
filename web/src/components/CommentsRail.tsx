import { memo, useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from "react";
import styles from "./CommentsRail.module.css";
import type { CommentInfo } from "../types";
import { useT } from "../i18n";
import { useCommentsContext } from "./CommentsContext";
import { clearCommentHighlights, resolveAnchorRange, setCommentHighlights } from "./quoteAnchor";
import { insertQuoteIntoThread } from "./tailInsert";
import { commentExcerptDisplay } from "./quoteText";
import {
  FLOAT_EDGE_GAP,
  floatCardPosition,
  leaderLinePath,
  RAIL_LEFT,
  railMinWrapWidth,
  railVisibleIds,
  resolveRailPositions,
  type FloatAnchor,
  type FloatPos,
  type RailItem,
} from "./comments/railLayout";

// Word 式右侧评论边注栏：绝对定位于 .stream-with-nav 内容坐标系内，随正文滚动，
// 不用 fixed 覆盖层也不监听 scroll 追位。宽不足门槛时降级为锚点浮卡
// （点高亮源文开/收单卡），绝不压住正文或 msg-nav。
type Mode = "hidden" | "rail" | "float";

interface Line {
  id: string;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  active: boolean;
}

interface Measure {
  mode: Mode;
  wrapWidth: number;
  svgHeight: number;
  positions: Map<string, number>;
  lines: Line[];
  floatPos: FloatPos | null;
}

const INITIAL: Measure = { mode: "hidden", wrapWidth: 0, svgHeight: 0, positions: new Map(), lines: [], floatPos: null };
const EMPTY_COMMENTS: CommentInfo[] = [];

function signatureOf(m: Measure): string {
  const pos = Array.from(m.positions, ([id, y]) => `${id}:${Math.round(y * 2) / 2}`).join(",");
  const lines = m.lines
    .map((l) => `${l.id}:${Math.round(l.x1)}:${Math.round(l.y1)}:${Math.round(l.y2)}:${l.active ? 1 : 0}`)
    .join(",");
  const fp = m.floatPos ? `${Math.round(m.floatPos.top)}:${Math.round(m.floatPos.left)}:${Math.round(m.floatPos.width)}` : "";
  return `${m.mode}|${Math.round(m.wrapWidth)}|${Math.round(m.svgHeight)}|${pos}|${lines}|${fp}`;
}

// msg-nav 真在显形（≤1100px 视口被 CSS 隐藏 → 无 client rects）：只有它在场才预留 38px。
function msgNavVisible(): boolean {
  const el = document.querySelector("[data-msg-nav]");
  return el !== null && el.getClientRects().length > 0;
}

// 命中源文高亮：三档（open / active / resolved）都可点开浮卡。
function hitCommentAnchor(comments: readonly CommentInfo[], x: number, y: number): string | null {
  for (const c of comments) {
    if (!c.anchor.lead) continue;
    const range = resolveAnchorRange(document, c.anchor);
    if (!range) continue;
    const rects = range.getClientRects();
    for (let i = 0; i < rects.length; i++) {
      const r = rects[i];
      if (r.width > 0.5 && x >= r.left - 2 && x <= r.right + 2 && y >= r.top - 2 && y <= r.bottom + 2) return c.id;
    }
  }
  return null;
}

function timeText(raw: string): string {
  const ms = Date.parse(raw);
  if (!Number.isFinite(ms)) return "";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// memo：父 BlockStream 在流式期间随 liveMap 每帧重渲，props（winRevision 原始值 + 稳定 ref）
// 与评论 context（useComments 已稳定化）不变时跳过整栏重渲，只在评论/激活/窗口挂载变化时更新。
function CommentsRail({
  threadId,
  winRevision,
  wrapRef,
}: {
  threadId: string;
  winRevision: number;
  /** .stream-with-nav，即使侧栏隐藏也存在，用于量测门槛宽度与内容高度。 */
  wrapRef: { current: HTMLDivElement | null };
}) {
  const t = useT();
  const ctx = useCommentsContext();
  const [measure, setMeasure] = useState<Measure>(INITIAL);
  const [confirmId, setConfirmId] = useState<string | null>(null);
  // 正文行内编辑：editingId 指向正在编辑的卡，draft 是其草稿（保存走 ctx.update PATCH body）。
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editDraft, setEditDraft] = useState("");
  const [editSaving, setEditSaving] = useState(false);
  const railRef = useRef<HTMLDivElement | null>(null);
  const heightsRef = useRef(new Map<string, number>());
  const lastKnownRef = useRef(new Map<string, { x: number; y: number }>());
  const rafRef = useRef(0);
  const scheduleRef = useRef<() => void>(() => {});
  const computeRef = useRef<() => void>(() => {});

  const comments = ctx?.comments ?? EMPTY_COMMENTS;
  const activeId = ctx?.activeId ?? null;

  const compute = useCallback(() => {
    const wrap = wrapRef.current;
    if (!wrap) return;
    const wrapRect = wrap.getBoundingClientRect();
    const wrapWidth = wrapRect.width;
    // 只用布局高度（getBoundingClientRect）：wrap.scrollHeight 会把绝对定位的引线 SVG/卡片
    // 溢出也算进去，回喂 svgHeight 会形成只增不减的棘轮与幽灵滚动区。
    const wrapHeight = wrapRect.height;
    // 宽不足门槛（且 msg-nav 在场时含 38px 预留）→ 降级为锚点浮卡。
    const rail = wrapWidth >= railMinWrapWidth(msgNavVisible());
    const items: RailItem[] = [];
    const visibility: Array<{ id: string; status: "open" | "resolved"; anchored: boolean }> = [];
    const rawLines: Array<{ id: string; x1: number; y1: number; active: boolean }> = [];
    let activeAnchor: FloatAnchor | null = null;

    for (const c of comments) {
      let ax: number | null = null;
      let ay: number | null = null;
      let anchor: FloatAnchor | null = null;
      let resolved = false;
      let anchored = false;
      const range = c.anchor.lead ? resolveAnchorRange(document, c.anchor) : null;
      if (range) {
        const rects = Array.from(range.getClientRects()).filter((r) => r.width > 0.5 && r.height > 0.5);
        if (rects.length > 0) {
          // 取选区首行：右缘作为引线起点、行中作为 Y（多行选区不从末行牵引）。
          const top = rects[0].top;
          const firstLine = rects.filter((r) => r.top < top + Math.max(4, rects[0].height / 2));
          const yMin = Math.min(...firstLine.map((r) => r.top));
          const yMax = Math.max(...firstLine.map((r) => r.bottom));
          const right = Math.max(...firstLine.map((r) => r.right));
          ax = right - wrapRect.left;
          ay = (yMin + yMax) / 2 - wrapRect.top;
          anchor = { right: ax, bottom: yMax - wrapRect.top };
          resolved = true;
          anchored = true;
          lastKnownRef.current.set(c.id, { x: ax, y: ay });
        }
      }
      if (ay === null) {
        // 锚不在当前分页窗口（DOM 无文本）时用 #seg-<seg> 壳 rect 近似；再退 lastKnown 缓存。
        const seg = c.anchor.seg;
        const segEl = seg ? document.getElementById(`seg-${seg}`) : null;
        if (segEl) {
          const r = segEl.getBoundingClientRect();
          ax = r.right - wrapRect.left;
          ay = r.top + 12 - wrapRect.top;
          anchored = true;
          anchor = { right: ax, bottom: r.top + 24 - wrapRect.top };
          lastKnownRef.current.set(c.id, { x: ax, y: ay });
        } else {
          const cached = lastKnownRef.current.get(c.id);
          ax = cached?.x ?? null;
          ay = cached?.y ?? null;
          if (cached) anchor = { right: cached.x, bottom: cached.y + 12 };
        }
      }
      if (c.id === activeId) activeAnchor = anchor;
      // anchored 只认 range/seg 真定位；lastKnown 缓存定位不算（防旧批注堆进当前视口）。
      visibility.push({ id: c.id, status: c.status, anchored });
      items.push({ id: c.id, anchorY: ay });
      // 引线只画 active 一条：全画会横贯正文成噪声，卡片位置本身已表意。
      if (resolved && c.id === activeId && ax !== null && ay !== null) {
        rawLines.push({ id: c.id, x1: ax, y1: ay, active: c.id === activeId });
      }
    }

    const visibleIds = railVisibleIds(visibility, activeId);
    const mode: Mode = comments.length === 0 || (rail && visibleIds.size === 0) ? "hidden" : rail ? "rail" : "float";
    const positions =
      mode === "rail"
        ? resolveRailPositions(items.filter((it) => visibleIds.has(it.id)), heightsRef.current)
        : new Map<string, number>();
    const lines: Line[] = [];
    // 非 rail 不带 wrapHeight 进签名：否则流式内容长高（不涉评论）也会刷 measure 重渲。
    let maxBottom = mode === "rail" ? wrapHeight : 0;
    if (mode === "rail") {
      for (const l of rawLines) {
        const y = positions.get(l.id);
        if (y === undefined) continue;
        const h = heightsRef.current.get(l.id) ?? 0;
        lines.push({ ...l, x2: RAIL_LEFT, y2: y + Math.min(Math.max(h / 2, 12), 32) });
      }
      for (const [id, y] of positions) {
        maxBottom = Math.max(maxBottom, y + (heightsRef.current.get(id) ?? 0) + 16);
      }
    }
    // 浮卡：贴 active 评论锚首行下方；锚完全定位不到时停靠 wrap 顶部左侧，内容仍可达。
    const floatPos =
      mode === "float" ? floatCardPosition(activeAnchor ?? { right: FLOAT_EDGE_GAP, bottom: 0 }, wrapWidth) : null;
    const next: Measure = { mode, wrapWidth, svgHeight: maxBottom, positions, lines, floatPos };
    setMeasure((prev) => (signatureOf(prev) === signatureOf(next) ? prev : next));
  }, [comments, activeId, wrapRef]);

  const schedule = useCallback(() => {
    if (rafRef.current) return;
    rafRef.current = window.requestAnimationFrame(() => {
      rafRef.current = 0;
      computeRef.current();
    });
  }, []);

  useLayoutEffect(() => {
    computeRef.current = compute;
    scheduleRef.current = schedule;
  }, [compute, schedule]);

  // 评论/active/win.revision 变或窗尺寸变 → rAF 合帧重算。
  useEffect(() => {
    schedule();
  }, [schedule, comments, activeId, winRevision]);

  // 删评论后清缓存，防同一 Thread 内反复建删累积残项（陈旧 confirmId 不再匹配任何卡片，无害）。
  useEffect(() => {
    const alive = new Set(comments.map((c) => c.id));
    for (const id of heightsRef.current.keys()) if (!alive.has(id)) heightsRef.current.delete(id);
    for (const id of lastKnownRef.current.keys()) if (!alive.has(id)) lastKnownRef.current.delete(id);
  }, [comments]);

  // wrap 尺寸变化（侧栏伸缩/面板开合/内容增长）：ResizeObserver 仅触发重算，不直接 setState。
  useEffect(() => {
    const wrap = wrapRef.current;
    if (!wrap || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => scheduleRef.current());
    ro.observe(wrap);
    return () => ro.disconnect();
  }, [wrapRef]);

  // 卡片高度实测：单个 ResizeObserver 观察全部卡片（top 变化不改高度，不产生自激循环）；
  // 只在卡片集合变化时重挂 observer，文本改动触发的重算不拆装。
  const cardIdsSig = comments.map((c) => c.id).join("|");
  const railMode = measure.mode === "rail";
  useEffect(() => {
    const rail = railRef.current;
    if (!railMode || !rail || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        const el = e.target as HTMLElement;
        const id = el.dataset.commentId;
        if (!id) continue;
        const box = e.borderBoxSize?.[0];
        const h = typeof box?.blockSize === "number" ? box.blockSize : el.offsetHeight;
        if (Math.abs((heightsRef.current.get(id) ?? 0) - h) > 0.5) {
          heightsRef.current.set(id, h);
          scheduleRef.current();
        }
      }
    });
    for (const el of rail.querySelectorAll<HTMLElement>(`.${styles.commentCard}[data-comment-id]`)) ro.observe(el);
    return () => ro.disconnect();
  }, [cardIdsSig, railMode]);

  // 窄屏浮卡：点高亮源文开/收卡，点别处收起；拖选划词不算点击（留给选区评论浮层）。
  useEffect(() => {
    if (!ctx || comments.length === 0) return;
    const wrap = wrapRef.current;
    if (!wrap) return;
    const onClick = (ev: MouseEvent) => {
      const sel = window.getSelection();
      if (sel && !sel.isCollapsed) return;
      const target = ev.target instanceof Element ? ev.target : null;
      if (target?.closest(`.${styles.commentsFloat}`) || target?.closest(`.${styles.commentsRail}`)) return;
      const hit = hitCommentAnchor(comments, ev.clientX, ev.clientY);
      if (hit !== null) ctx.setActiveId(hit === ctx.activeId ? null : hit);
      else if (ctx.activeId !== null) ctx.setActiveId(null);
    };
    wrap.addEventListener("click", onClick);
    return () => wrap.removeEventListener("click", onClick);
  }, [ctx, comments, wrapRef]);

  // 源文高亮：active（正在看）/ open（未解决）/ resolved（已解决，弱一档仍留标记）；不支持则降级不报错。
  useEffect(() => {
    setCommentHighlights(
      comments
        .filter((c) => c.anchor.lead)
        .map((c) => ({
          anchor: c.anchor,
          state: c.id === activeId ? "active" : c.status === "resolved" ? "resolved" : "open",
        })),
    );
    return () => clearCommentHighlights();
  }, [comments, activeId, winRevision]);

  useEffect(() => () => {
    if (rafRef.current) window.cancelAnimationFrame(rafRef.current);
    clearCommentHighlights();
  }, []);

  if (!ctx || measure.mode === "hidden") return null;

  // pending 回源与 label 跳转统一在 BlockStream（边注栏/浮卡之外仍可回源）。
  const handleCardClick = (c: CommentInfo) => {
    ctx?.jumpToComment(c.id);
    setConfirmId(null);
    schedule();
  };

  const startEdit = (c: CommentInfo) => {
    setConfirmId(null);
    setEditingId(c.id);
    setEditDraft(c.body);
    schedule();
  };
  const saveEdit = async (id: string) => {
    const body = editDraft.trim();
    if (body === "" || editSaving || !ctx) return;
    setEditSaving(true);
    try {
      const saved = await ctx.update(id, { body });
      if (saved) setEditingId(null);
    } finally {
      setEditSaving(false);
      schedule();
    }
  };

  const renderCard = (c: CommentInfo, style?: CSSProperties) => (
    <div
      key={c.id}
      data-comment-id={c.id}
      className={`${styles.commentCard}${c.status === "resolved" ? ` ${styles.isResolved}` : ""}${c.id === activeId ? ` ${styles.isActive}` : ""}`}
      style={style}
    >
      {/* 跳转做成卡片主区按钮、动作按钮同级：div role=button 内嵌 button 会让
          键盘 Space/Enter 被父层 preventDefault 抢走，操作按钮无法键盘触达。 */}
      {editingId === c.id ? (
        <div className={styles.commentCardMain}>
          <span className={styles.commentExcerpt}>{commentExcerptDisplay(c.excerpt)}</span>
          <textarea
            className={styles.commentEditInput}
            value={editDraft}
            autoFocus
            rows={3}
            aria-label={t("编辑评论正文")}
            onChange={(e) => setEditDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void saveEdit(c.id);
              } else if (e.key === "Escape") {
                setEditingId(null);
              }
            }}
          />
        </div>
      ) : (
        <button type="button" className={styles.commentCardMain} title={c.excerpt} onClick={() => handleCardClick(c)}>
          <span className={styles.commentExcerpt}>{commentExcerptDisplay(c.excerpt)}</span>
          <span className={styles.commentBody}>{c.body}</span>
        </button>
      )}
      <div className={styles.commentMeta}>
        <span className={styles.commentTime}>{timeText(c.createdAt)}</span>
        <span className={styles.commentActions}>
          {editingId === c.id ? (
            <>
              <button
                type="button"
                className={styles.commentAction}
                disabled={editSaving || editDraft.trim() === ""}
                onClick={() => void saveEdit(c.id)}
              >
                {editSaving ? t("保存中…") : t("保存")}
              </button>
              <button type="button" className={styles.commentAction} disabled={editSaving} onClick={() => setEditingId(null)}>
                {t("取消")}
              </button>
            </>
          ) : (
            <button type="button" className={styles.commentAction} onClick={() => startEdit(c)}>
              {t("编辑")}
            </button>
          )}
          <button
            type="button"
            className={styles.commentAction}
            onClick={() =>
              insertQuoteIntoThread(threadId, {
                text: c.excerpt,
                comment: c.body,
                commentId: c.id,
                anchor: c.anchor,
              })
            }
          >
            {t("插入编辑框")}
          </button>
          <button
            type="button"
            className={styles.commentAction}
            onClick={() => void ctx.update(c.id, { status: c.status === "open" ? "resolved" : "open" })}
          >
            {c.status === "open" ? t("已解决") : t("重新打开")}
          </button>
          {confirmId === c.id ? (
            <span className={styles.commentConfirm}>
              {t("确认删除？")}
              <button
                type="button"
                className={`${styles.commentAction} ${styles.isDanger}`}
                onClick={() => {
                  setConfirmId(null);
                  void ctx.remove(c.id);
                }}
              >
                {t("删除")}
              </button>
              <button type="button" className={styles.commentAction} onClick={() => setConfirmId(null)}>
                {t("取消")}
              </button>
            </span>
          ) : (
            <button type="button" className={styles.commentAction} onClick={() => setConfirmId(c.id)}>
              {t("删除")}
            </button>
          )}
        </span>
      </div>
    </div>
  );

  // 窄屏浮卡：只显 active 评论的单张卡，贴在其锚点原文下方（点高亮源文开/收）。
  if (measure.mode === "float") {
    const active = activeId === null ? null : comments.find((c) => c.id === activeId) ?? null;
    if (!active || !measure.floatPos) return null;
    return (
      <div
        className={styles.commentsFloat}
        style={{ top: measure.floatPos.top, left: measure.floatPos.left, width: measure.floatPos.width }}
        aria-label={t("边注评论")}
      >
        {renderCard(active)}
      </div>
    );
  }

  return (
    <div className={styles.commentsRail} ref={railRef} aria-label={t("边注评论")}>
      {measure.lines.length > 0 && (
        <svg
          className={styles.commentsLeaderLines}
          style={{ left: -RAIL_LEFT, width: measure.wrapWidth }}
          width={measure.wrapWidth}
          height={measure.svgHeight}
          viewBox={`0 0 ${measure.wrapWidth} ${measure.svgHeight}`}
          aria-hidden="true"
        >
          {measure.lines.map((l) => (
            <path
              key={l.id}
              className={l.active ? `${styles.commentLeader} ${styles.isActive}` : styles.commentLeader}
              d={leaderLinePath(l.x1, l.y1, l.x2, l.y2)}
            />
          ))}
        </svg>
      )}
      {comments.filter((c) => measure.positions.has(c.id)).map((c) => renderCard(c, { top: measure.positions.get(c.id) ?? 0 }))}
    </div>
  );
}

export default memo(CommentsRail);
