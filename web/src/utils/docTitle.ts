import { unreadCountText } from "./unreadCount";

// document.title 的唯一写入点：i18n 基标题（随 locale 变）与收件箱未读计数两处来源都经此合成，
// 谁先谁后都不互相覆盖。未读 N>0 时前缀 (N)（>99 压 99+），标签页/窗口不聚焦也看得见。
let base = "";
let unread = 0;

function apply(): void {
  if (typeof document === "undefined") return;
  const prefix = unread > 0 ? `(${unreadCountText(unread)}) ` : "";
  document.title = `${prefix}${base}`;
}

export function setDocTitleBase(next: string): void {
  base = next;
  apply();
}

export function setDocTitleUnread(n: number): void {
  unread = Number.isFinite(n) ? Math.max(0, Math.floor(n)) : 0;
  apply();
}
