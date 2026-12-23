// 底栏「在途」徽标：选中 Thread 的 WakeQueue（SubThread 终态回调 FIFO）与后台 exec。
// 开合模型完整复用 StatusBar 的 ContextTree：hover 300ms 预展 + click 钉住 +
// Esc / outside mousedown 关闭；徽标与面板同一 ref 安全岛，计数全缺省时不渲染。
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { formatTimeShort } from "../utils/time";
import type { InflightData } from "../hooks/useInflight";
import { Icon } from "./icons";

// 标题/命令串可能极长：DOM 里只放有限字符，完整内容仍在 title 里可看。
function clip(s: string, max: number): string {
  return s.length > max ? `${s.slice(0, max)}…` : s;
}

// 开始时间走 utils/time 唯一入口转本机时区（后端下发 UTC RFC3339，直接截 ISO 串会把
// UTC 时分秒当本地时间显示）；同一瞬时不在渲染期调 Date.now，格式化本身与当前时刻无关。
export function formatJobStart(startedAt: string | undefined): string | null {
  if (!startedAt) return null;
  const local = formatTimeShort(startedAt);
  return local ? `开始 ${local}` : clip(startedAt, 32);
}

function InflightPanel({ id, data }: { id: string; data: InflightData }) {
  const waking = data.waking ?? 0;
  const bgRunning = data.bgRunning ?? 0;
  const wake = data.wakeQueue;
  // 后端保留 running + 最近 8 条终态供审计；终态已由对话流 done 卡片承载，面板只列 running。
  const runningJobs = (data.bgJobs ?? []).filter((job) => job.status === "running");
  // 空段整段不渲染；只有「计数 > 0 但明细缺失」（旧快照/非驻留线程）才给一句提示。
  const showWake = (wake !== undefined && wake.length > 0) || (wake === undefined && waking > 0);
  const showJobs = runningJobs.length > 0 || (data.bgJobs === undefined && bgRunning > 0);
  return (
    <div id={id} className="inflight-panel" role="group" aria-label="在途状态详情">
      {showWake ? (
        <div className="inflight-section">
          <div className="inflight-title">唤醒队列</div>
          <div className="inflight-note">父 turn 结束后逐条起新 turn 消费</div>
          {wake === undefined ? (
            <div className="inflight-empty">明细待快照</div>
          ) : (
            <ul className="inflight-list">
              {wake.map((item, idx) => (
                <li
                  key={`${item.name}-${idx}`}
                  className="inflight-row"
                  title={item.label ?? item.name}
                >
                  <span className={item.source === "exec" ? "inflight-src is-exec" : "inflight-src"}>
                    {item.source === "exec" ? "后台命令" : "SubThread"}
                  </span>
                  <span className="inflight-label">{clip(item.label ?? item.name, 80)}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      ) : null}
      {showJobs ? (
        <div className="inflight-section">
          <div className="inflight-title">后台命令</div>
          {runningJobs.length === 0 ? (
            <div className="inflight-empty">明细待快照</div>
          ) : (
            <ul className="inflight-list">
              {runningJobs.map((job) => {
                const meta = [
                  formatJobStart(job.startedAt),
                  job.timeoutSec != null ? `超时 ${job.timeoutSec}s` : null,
                ]
                  .filter(Boolean)
                  .join(" · ");
                return (
                  <li key={job.id} className="inflight-row is-job is-running" title={job.cmd}>
                    <div className="inflight-job-top">
                      <Icon name="terminal" size={12} />
                      <span className="inflight-cmd">{clip(job.cmd, 120)}</span>
                    </div>
                    {meta ? <div className="inflight-job-meta">{meta}</div> : null}
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      ) : null}
    </div>
  );
}

function InflightBadgeInner({
  data,
  waking,
  bgRunning,
}: {
  data?: InflightData;
  waking: number;
  bgRunning: number;
}) {
  const panelId = `${useId().replace(/[^a-zA-Z0-9_-]/g, "")}-panel`;
  const wrapRef = useRef<HTMLSpanElement | null>(null);
  const enterTimer = useRef<number | undefined>(undefined);
  const leaveTimer = useRef<number | undefined>(undefined);
  const [pinned, setPinned] = useState(false);
  const [preview, setPreview] = useState(false);
  const open = pinned || preview;

  const text = [
    waking > 0 ? `队列 ${waking}` : "",
    bgRunning > 0 ? `后台 ${bgRunning}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const title = `在途 ${text} · SubThread 回调排队与后台 exec 命令，悬停或点击看明细`;

  const clearEnter = useCallback(() => {
    if (enterTimer.current !== undefined) window.clearTimeout(enterTimer.current);
    enterTimer.current = undefined;
  }, []);
  const clearLeave = useCallback(() => {
    if (leaveTimer.current !== undefined) window.clearTimeout(leaveTimer.current);
    leaveTimer.current = undefined;
  }, []);
  const close = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned(false);
    setPreview(false);
  }, [clearEnter, clearLeave]);

  useEscapeKey(open, close);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (wrapRef.current && e.target instanceof Node && !wrapRef.current.contains(e.target)) close();
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open, close]);
  useEffect(() => () => { clearEnter(); clearLeave(); }, [clearEnter, clearLeave]);

  const onEnter = useCallback(() => {
    clearLeave();
    if (!pinned && enterTimer.current === undefined) {
      enterTimer.current = window.setTimeout(() => { enterTimer.current = undefined; setPreview(true); }, 300);
    }
  }, [clearLeave, pinned]);
  const onLeave = useCallback(() => {
    clearEnter();
    if (leaveTimer.current === undefined) {
      leaveTimer.current = window.setTimeout(() => { leaveTimer.current = undefined; setPreview(false); }, 200);
    }
  }, [clearEnter]);
  const onTogglePin = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned((v) => !v);
    setPreview(false);
  }, [clearEnter, clearLeave]);
  const onFocusBadge = useCallback(() => {
    clearLeave();
    setPreview(true);
  }, [clearLeave]);

  return (
    <span ref={wrapRef} className="inflight-wrap" onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <button
        type="button"
        className="inflight-badge"
        onClick={onTogglePin}
        onFocus={onFocusBadge}
        onBlur={onLeave}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-label={title}
        title={title}
      >
        {text}
      </button>
      {open ? <InflightPanel id={panelId} data={data ?? {}} /> : null}
    </span>
  );
}

// 计数省略=未知/0：两者皆空时不挂 DOM，避免无在途的 Thread 常驻一枚空徽标。
export function InflightBadge({ inflight }: { inflight?: InflightData }) {
  const waking = inflight?.waking ?? 0;
  const bgRunning = inflight?.bgRunning ?? 0;
  if (waking <= 0 && bgRunning <= 0) return null;
  return <InflightBadgeInner data={inflight} waking={waking} bgRunning={bgRunning} />;
}
