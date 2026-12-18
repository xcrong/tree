import type { Message } from "../types";

// 按 user 切段：每段 = 一条 user + 其后非 user，直到下一条 user。
// userIdx 只定位消息内容；段 key/锚点 id 走 segKey(msgs, seg) 的内容签名，
// 压缩在流尾追加压缩块不移动已有消息下标，前后仍互相对齐（见 utils/streamKeys）。
// 压缩块（user 单块独占的 compact 消息）不切段：它是流里按时间发生的普通一员，
// 由段内 plan 按序收成压缩卡片；切段只认真正的用户发言。
function isCompactOnly(m: Message): boolean {
  const bs = m.Blocks ?? [];
  return m.Role === "user" && bs.length > 0 && bs.every((b) => b.Kind === "compact");
}

export type SegRange = { userIdx: number | null; start: number; end: number };

export function splitSegs(msgs: Message[]): SegRange[] {
  const segs: SegRange[] = [];
  if (msgs.length > 0) {
    const firstIsUser = msgs[0].Role === "user" && !isCompactOnly(msgs[0]);
    let segStart = 0;
    let segUser: number | null = firstIsUser ? 0 : null;
    for (let k = 1; k <= msgs.length; k++) {
      if (k === msgs.length || (msgs[k].Role === "user" && !isCompactOnly(msgs[k]))) {
        segs.push({ userIdx: segUser, start: segStart, end: k });
        if (k < msgs.length) {
          segStart = k;
          segUser = k;
        }
      }
    }
  }
  return segs;
}
