// 时间格式化唯一入口（短/长两档）：消息时间章、压缩卡、Git 提交/stash 时间都走这里。
// 输入是后端原串（RFC3339 / git %ci "YYYY-MM-DD HH:mm:ss +0000"），非法/缺失返回 ""（不编时间）。
// 调用方展示时用 <time dateTime={原串}> 保留原值入属性。

function parseTime(raw: string | undefined): Date | null {
  if (!raw) return null;
  const text = raw.trim();
  if (text === "") return null;
  // git %ci 是非标准 ISO（空格分隔、偏移无冒号）：先归一成 ISO 再解析，
  // 各浏览器对非标准格式的偏移解释不一致（Safari 直接 Invalid Date）。
  const m = /^(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2}:\d{2}) ([+-]\d{2})(\d{2})$/.exec(text);
  const iso = m ? `${m[1]}T${m[2]}${m[3]}:${m[4]}` : text;
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? null : d;
}

const pad2 = (n: number): string => String(n).padStart(2, "0");

// 短档：当天 HH:mm，跨天 MM-DD HH:mm（消息时间章等紧凑位置）。
export function formatTimeShort(raw: string | undefined): string {
  const d = parseTime(raw);
  if (!d) return "";
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  if (sameDay) return hm;
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${hm}`;
}

// 长档：YYYY-MM-DD HH:mm（压缩卡、Git 提交/stash 等需要完整日期的位置）。
export function formatTimeLong(raw: string | undefined): string {
  const d = parseTime(raw);
  if (!d) return "";
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}
