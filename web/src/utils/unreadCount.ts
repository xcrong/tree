// 未读数的展示口径唯一真源：>99 压成 99+（收起轨角标 / 收件箱 chip / 标签页标题共用）。
export function unreadCountText(n: number): string {
  const v = Number.isFinite(n) ? Math.max(0, Math.floor(n)) : 0;
  return v > 99 ? "99+" : String(v);
}
