// 底栏「在途」徽标：选中 Thread 的 WakeQueue（SubThread 终态回调 FIFO）与后台 exec。
// 开合模型与 ContextTree 共用 useHoverPeek：hover 300ms 预展 + click 钉住 +
// Esc / outside mousedown 关闭；徽标与面板同一 ref 安全岛，计数全缺省时不渲染。
import { useId } from "react";
import { t, useT } from "../i18n";
import { useHoverPeek } from "../hooks/useHoverPeek";
import { formatTimeShort } from "../utils/time";
import type { InflightData } from "../hooks/useInflight";
import type { WakeQueueItem } from "../types";
import { Icon } from "./icons";
import shellStyles from "./shell.module.css";

// 标题/命令串可能极长：DOM 里只放有限字符，完整内容仍在 title 里可看。
function clip(s: string, max: number): string {
  return s.length > max ? `${s.slice(0, max)}…` : s;
}

// 唤醒队列 chip 文案：source 由后端按 done 块 Args 归类（internal/transport/http_dto.go toWakeQueue）。
// 未知/缺省落 SubThread（历史数据兼容）。
function wakeSourceLabel(source: WakeQueueItem["source"] | undefined): string {
  switch (source) {
    case "exec":
      return t("后台命令");
    case "user":
      return t("提示词");
    case "calendar":
      return t("日历提醒");
    case "thread_failed":
      return t("Thread 失败");
    case "thread_succeeded":
      return t("Thread 完成");
    case "thread_needs_user":
      return t("等你决策");
    default:
      return t("SubThread");
  }
}

// 开始时间走 utils/time 唯一入口转本机时区（后端下发 UTC RFC3339，直接截 ISO 串会把
// UTC 时分秒当本地时间显示）；同一瞬时不在渲染期调 Date.now，格式化本身与当前时刻无关。
export function formatJobStart(startedAt: string | undefined): string | null {
  if (!startedAt) return null;
  const local = formatTimeShort(startedAt);
  return local ? t("开始 {local}", { local }) : clip(startedAt, 32);
}

function InflightPanel({ id, data }: { id: string; data: InflightData }) {
  const t = useT();
  const waking = data.waking ?? 0;
  const bgRunning = data.bgRunning ?? 0;
  const wake = data.wakeQueue;
  // 后端保留 running + 最近 8 条终态供审计；终态已由对话流 done 卡片承载，面板只列 running。
  const runningJobs = (data.bgJobs ?? []).filter((job) => job.status === "running");
  // 空段整段不渲染；只有「计数 > 0 但明细缺失」（旧快照/非驻留线程）才给一句提示。
  const showWake = (wake !== undefined && wake.length > 0) || (wake === undefined && waking > 0);
  const showJobs = runningJobs.length > 0 || (data.bgJobs === undefined && bgRunning > 0);
  return (
    <div id={id} className={shellStyles.inflightPanel} role="group" aria-label={t("在途状态详情")}>
      {showWake ? (
        <div className={shellStyles.inflightSection}>
          <div className={shellStyles.inflightTitle}>{t("唤醒队列")}</div>
          <div className={shellStyles.inflightNote}>{t("父 turn 结束后逐条起新 turn 消费")}</div>
          {wake === undefined ? (
            <div className={shellStyles.inflightEmpty}>{t("明细待快照")}</div>
          ) : (
            <ul className={shellStyles.inflightList}>
              {wake.map((item, idx) => (
                <li
                  key={`${item.name}-${idx}`}
                  className={shellStyles.inflightRow}
                  title={item.label ?? item.name}
                >
                  <span className={item.source === "exec" ? `${shellStyles.inflightSrc} ${shellStyles.isExec}` : shellStyles.inflightSrc}>
                    {wakeSourceLabel(item.source)}
                  </span>
                  <span className={shellStyles.inflightLabel}>{clip(item.label ?? item.name, 80)}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      ) : null}
      {showJobs ? (
        <div className={shellStyles.inflightSection}>
          <div className={shellStyles.inflightTitle}>{t("后台命令")}</div>
          {runningJobs.length === 0 ? (
            <div className={shellStyles.inflightEmpty}>{t("明细待快照")}</div>
          ) : (
            <ul className={shellStyles.inflightList}>
              {runningJobs.map((job) => {
                const meta = [
                  formatJobStart(job.startedAt),
                  job.timeoutSec != null ? t("超时 {n}s", { n: job.timeoutSec }) : null,
                ]
                  .filter(Boolean)
                  .join(" · ");
                return (
                  <li key={job.id} className={`${shellStyles.inflightRow} ${shellStyles.isJob} ${shellStyles.isRunning}`} title={job.cmd}>
                    <div className={shellStyles.inflightJobTop}>
                      <Icon name="terminal" size={12} />
                      <span className={shellStyles.inflightCmd}>{clip(job.cmd, 120)}</span>
                    </div>
                    {meta ? <div className={shellStyles.inflightJobMeta}>{meta}</div> : null}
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
  const t = useT();
  const { wrapRef, open, onEnter, onLeave, onTogglePin, onFocus } = useHoverPeek();

  const text = [
    waking > 0 ? t("队列 {n}", { n: waking }) : "",
    bgRunning > 0 ? t("后台 {n}", { n: bgRunning }) : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const title = t("在途 {text} · SubThread 回调排队与后台 exec 命令，悬停或点击看明细", { text });

  return (
    <span ref={wrapRef} className={shellStyles.inflightWrap} onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <button
        type="button"
        className={shellStyles.inflightBadge}
        onClick={onTogglePin}
        onFocus={onFocus}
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
