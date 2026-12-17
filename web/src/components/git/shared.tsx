import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { toErrorMessage } from "../../api/client";
import { log } from "../../log";
import type { GitChangeStatus } from "../../types";
import { Icon } from "../icons";

// Git 视图（crossh 风格 6 页）跨页共用的小件：提示、工具条、确认条、状态字形、栏宽拖拽。
// 窄屏（<900px）单列：列表与详情互斥显示、详情带返回钮（与 crossh compact 布局同口径）。

const COMPACT_QUERY = "(max-width: 899px)";

export function useIsCompact(): boolean {
  const [compact, setCompact] = useState(() => window.matchMedia(COMPACT_QUERY).matches);
  useEffect(() => {
    const mq = window.matchMedia(COMPACT_QUERY);
    const onChange = () => setCompact(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  return compact;
}

// 左列表栏宽：太窄读不到路径、太宽把 diff 挤没。
export const PANE_DEFAULT_WIDTH = 420;
const PANE_MIN_WIDTH = 260;
const PANE_MAX_WIDTH = 720;

export function clampPaneWidth(w: number): number {
  return Math.max(PANE_MIN_WIDTH, Math.min(PANE_MAX_WIDTH, Math.round(w)));
}

// 拖拽按位移直接改宽：move/up/cancel 都挂 window，指针拖出栏外也不丢事件；
// pointercancel 也要摘（触屏被系统手势接管时只发 cancel，不摘会留下拖拽监听跟着指针跑）。
export function startPaneResize(
  e: ReactPointerEvent<HTMLDivElement>,
  width: number,
  onWidth: (w: number) => void,
): void {
  e.preventDefault();
  const startX = e.clientX;
  const startWidth = width;
  const onMove = (ev: PointerEvent) => onWidth(clampPaneWidth(startWidth + ev.clientX - startX));
  const stop = () => {
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", stop);
    window.removeEventListener("pointercancel", stop);
  };
  window.addEventListener("pointermove", onMove);
  window.addEventListener("pointerup", stop);
  window.addEventListener("pointercancel", stop);
}

const PANE_RESIZE_STEP = 20;

// 分隔条：拖拽之外键盘也能调栏宽（role=separator + aria-value* 才读得出这是可调分栏）。
export function PaneResizer({ width, onWidth }: { width: number; onWidth: (w: number) => void }) {
  return (
    <div
      className="gv-resizer"
      role="separator"
      aria-orientation="vertical"
      aria-label="调整列表栏宽"
      aria-valuemin={PANE_MIN_WIDTH}
      aria-valuemax={PANE_MAX_WIDTH}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      onPointerDown={(e) => startPaneResize(e, width, onWidth)}
      onKeyDown={(e) => {
        if (e.key === "ArrowLeft") onWidth(clampPaneWidth(width - PANE_RESIZE_STEP));
        else if (e.key === "ArrowRight") onWidth(clampPaneWidth(width + PANE_RESIZE_STEP));
        else if (e.key === "Home") onWidth(PANE_MIN_WIDTH);
        else if (e.key === "End") onWidth(PANE_MAX_WIDTH);
        else return;
        e.preventDefault();
      }}
    />
  );
}

export function Hint({ text }: { text: string }) {
  return <div className="gv-hint">{text}</div>;
}

export function OpError({ text }: { text: string }) {
  if (text === "") return null;
  return (
    <div className="gv-op-error" role="alert">
      {text}
    </div>
  );
}

export function ConfirmBar({
  title,
  detail,
  children,
}: {
  title: string;
  detail?: string;
  children: ReactNode;
}) {
  return (
    <div className="gv-confirm" role="alert">
      <div className="gv-confirm-text">
        <div className="gv-confirm-title">{title}</div>
        {detail ? <div className="gv-confirm-detail">{detail}</div> : null}
      </div>
      <div className="gv-confirm-actions">{children}</div>
    </div>
  );
}

// 状态字形配色沿用 crossh：修改 warn / 新增与重命名 accent / 删除与冲突 danger / 未跟踪 faint。
const GLYPH_TONE: Record<GitChangeStatus, string> = {
  M: "gv-glyph-mod",
  A: "gv-glyph-add",
  D: "gv-glyph-del",
  R: "gv-glyph-ren",
  "!": "gv-glyph-conflict",
  "?": "gv-glyph-untracked",
};

// 字形本身对读屏是哑的：配一段 sr-only 文字，状态才不只靠形状/颜色表达。
const GLYPH_LABEL: Record<GitChangeStatus, string> = {
  M: "已修改",
  A: "新增",
  D: "删除",
  R: "重命名",
  "!": "冲突",
  "?": "未跟踪",
};

export function StatusGlyph({ status }: { status: GitChangeStatus }) {
  return (
    <>
      <span className={`gv-glyph ${GLYPH_TONE[status]}`} aria-hidden="true">
        {status}
      </span>
      <span className="sr-only">{GLYPH_LABEL[status]}</span>
    </>
  );
}

// 路径拆 basename + 目录：文件名主色、目录暗色，全路径放 title。
export function splitPath(path: string): { base: string; dir: string } {
  const idx = path.lastIndexOf("/");
  if (idx < 0) return { base: path, dir: "" };
  return { base: path.slice(idx + 1), dir: path.slice(0, idx) };
}

export function StatPair({ insertions, deletions }: { insertions: number; deletions: number }) {
  if (insertions === 0 && deletions === 0) return null;
  return (
    <span className="gv-stat">
      <span className="git-add">+{insertions}</span>
      <span className="git-del">−{deletions}</span>
    </span>
  );
}

export function RefreshButton({ loading, onRefresh }: { loading: boolean; onRefresh: () => void }) {
  return (
    <button
      type="button"
      className="gv-icon-btn"
      title="刷新"
      aria-label="刷新"
      disabled={loading}
      onClick={onRefresh}
    >
      <Icon name="refresh" size={14} strokeWidth={2} />
    </button>
  );
}

// 状态栏推拉与各子页写操作打的是后端同一个工作区：共用一把 busy，否则前端两套状态
// 各自放行、并发撞后端 409。ref 是同一 tick 内的同步闸门（state 要等下次渲染才生效），
// 只在回调里读写，不在渲染期碰。
export type GitBusyGate = {
  busy: boolean;
  tryStart: () => boolean;
  end: () => void;
};

export const GitBusyContext = createContext<GitBusyGate | null>(null);

// GitView 顶层用它造闸门，下游 useGitOp 与状态栏推拉共用它。
export function useGitBusyGate(): GitBusyGate {
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const tryStart = useCallback(() => {
    if (busyRef.current) return false;
    busyRef.current = true;
    setBusy(true);
    return true;
  }, []);
  const end = useCallback(() => {
    busyRef.current = false;
    setBusy(false);
  }, []);
  return useMemo(() => ({ busy, tryStart, end }), [busy, tryStart, end]);
}

// 写操作统一口径：飞行中不并发（后端同一工作区串行操作），失败把后端中文原文落到页面 banner。
// onFail 返回 true 表示调用方已接管这条错误（如工作树需二次确认后强制删除），此时不再显示 banner。
// 有 GitBusyContext 就挂共享闸门（状态栏推拉与子页写操作互相禁用），没有则退回本地闸门。
export function useGitOp(threadId: string, onDone: () => void) {
  const shared = useContext(GitBusyContext);
  const local = useGitBusyGate();
  const gate = shared ?? local;
  const [opError, setOpError] = useState("");
  const run = useCallback(
    async (fn: () => Promise<void>, event: string, onFail?: (message: string) => boolean) => {
      if (!gate.tryStart()) return;
      setOpError("");
      try {
        await fn();
        onDone();
      } catch (e) {
        log.warn(event, "Git 操作失败 thread=" + threadId, e);
        const message = toErrorMessage(e);
        if (!onFail?.(message)) setOpError(message);
      } finally {
        gate.end();
      }
    },
    [gate, onDone, threadId],
  );
  return { busy: gate.busy, opError, run };
}
