import { t } from "../i18n";

// dash 运行时长：startedAt 缺失/非法回空串（不编造）；不足 1 分钟按 1 分显示（mock 口径）。
export function formatRunningFor(startedAt: string | undefined, nowMs: number): string {
  if (!startedAt) return "";
  const start = Date.parse(startedAt);
  if (!Number.isFinite(start)) return "";
  const mins = Math.max(1, Math.floor((nowMs - start) / 60_000));
  if (mins < 60) return t("{n}分", { n: mins });
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  return m === 0 ? t("{h}时", { h }) : t("{h}时{m}分", { h, m });
}

// dash 今日用量紧凑格式：1.2M / 345k / 原数（token 量级一眼可读）。
export function formatUsageCompact(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return "0";
  if (tokens >= 1_000_000) return `${trimZero(tokens / 1_000_000)}M`;
  if (tokens >= 1_000) return `${trimZero(tokens / 1_000)}k`;
  return String(Math.floor(tokens));
}

function trimZero(v: number): string {
  const s = v.toFixed(1);
  return s.endsWith(".0") ? s.slice(0, -2) : s;
}
