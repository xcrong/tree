// 事件游标 `<epoch>-<seq>` 的解析与挑选（SSE `id:` 行、`?since=` 查询参数、
// 快照响应头 X-Event-Cursor 三者同形，纯函数不依赖 React）。
// epoch 是后端进程启动随机 ID（可能自带 `-`），故只能按最后一个 `-` 切分。
export interface EventCursor {
  epoch: string;
  seq: number;
}

// 非法/空串（快照未给可续传游标，属契约违背）返回 null，调用方按「不续传」处理。
export function parseCursor(raw: string | null | undefined): EventCursor | null {
  if (typeof raw !== "string") return null;
  const s = raw.trim();
  const cut = s.lastIndexOf("-");
  if (cut <= 0 || cut === s.length - 1) return null;
  const seq = Number(s.slice(cut + 1));
  if (!Number.isInteger(seq) || seq < 0) return null;
  return { epoch: s.slice(0, cut), seq };
}

// 从多份快照的游标里取最早的那个作为订阅起点（后端保证「先取游标再读状态」，
// 最早者最保守：重放重叠的事件由 rev 守卫消解，而晚于游标的事件一条都不会丢）。
// epoch 不一致（取快照期间后端重启过）一律返回 ""：无法判断新旧，直接不续传，
// 交给服务端 resync（reason=epoch/unknown） + 一次快照重拉自愈。
export function pickEarliestCursor(raws: ReadonlyArray<string | null | undefined>): string {
  const parsed = raws.map(parseCursor).filter((c): c is EventCursor => c !== null);
  if (parsed.length === 0) return "";
  const epoch = parsed[0].epoch;
  if (parsed.some((c) => c.epoch !== epoch)) return "";
  let min = parsed[0];
  for (const c of parsed) if (c.seq < min.seq) min = c;
  return `${min.epoch}-${min.seq}`;
}
