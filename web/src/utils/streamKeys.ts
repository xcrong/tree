import type { Block, Message } from "../types";

// BlockStream .stream.doc 同父级下 LiveMarkdown 与 TailInput 的 key 必须互异、且都随 thread 走。
// 修前两子共用 key={thread.id}，选中哪个 Thread，console 就刷哪个 th_* 的 duplicate key
//（本次 th_111/th_112）；都不随 thread 走则切 Thread不重挂、残留旧 live/草稿。
export function liveKey(threadId: string): string {
  return `live:${threadId}`;
}

export function tailKey(threadId: string): string {
  return `tail:${threadId}`;
}

// 内容哈希键基元：压缩改写头部会让消息下标整体平移，位置索引当 key 会串位，
// 故段/块身份改吃内容本身：toolcall 优先全局唯一 ToolID，其余块走全量内容哈希。
// 按 UTF-16 码元遍历（charCodeAt）而不做码点展开，避免长文的 [...s] 分配。

// FNV-1a 32 位，遍历码元；返回值恒为 8 位小写十六进制（[a-z0-9] 安全）。
export function hashStr(s: string): string {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h.toString(16).padStart(8, "0");
}

function safeId(id: string): string {
  return id.replace(/[^a-zA-Z0-9_-]+/g, "-").replace(/^-+|-+$/g, "") || "x";
}

// 单块内容签名：toolcall/toolresult 有全局唯一 ToolID 时原样用它（同 ID 即同一调用，
// 与位置无关）；其余用 Kind+ToolID+Name+全量 Text 等的哈希，同前缀不同后缀不碰撞靠全量参与。
export function blockSig(b: Block): string {
  const toolId = (b.ToolID ?? "").trim();
  if ((b.Kind === "toolcall" || b.Kind === "toolresult") && toolId) {
    return `tool-${safeId(toolId)}`;
  }
  const compact = b.Compact
    ? [
        b.Compact.mode ?? "",
        b.Compact.before ?? "",
        b.Compact.after ?? "",
        b.Compact.at ?? "",
        b.Compact.snapshotPath ?? "",
        b.Compact.archivePath ?? "",
        b.Compact.version ?? "",
        b.Compact.frames ?? "",
        b.Compact.omittedChars ?? "",
      ].join("\0")
    : "";
  const payload = [b.Kind ?? "", b.ToolID ?? "", b.Name ?? "", b.Text ?? "", b.Args ?? "", compact].join("\0");
  return `b-${hashStr(payload)}`;
}

// 整条消息签名：Role + 各块签名依次拼哈希，块序/角色任一变即变、头部平移不变。
// 按消息对象引用缓存：全仓 messages 不可变（append 换新数组），segKey 消歧要回扫前序消息算签名，
// 不缓存则每段都重哈希全部前文（长线程 O(n²×文长)）。
const msgSigCache = new WeakMap<Message, string>();
export function msgSig(m: Message): string {
  const hit = m && typeof m === "object" ? msgSigCache.get(m) : undefined;
  if (hit) return hit;
  const blocks = m?.Blocks ?? [];
  const sig = `m-${hashStr([m?.Role ?? "", ...blocks.map(blockSig)].join("\0"))}`;
  if (m && typeof m === "object") msgSigCache.set(m, sig);
  return sig;
}

export type SegLike = { userIdx?: number | null; start?: number; end?: number };

// 同签名在同一父级列表里第二次出现起加 -2/-3 消歧：seen 由调用方按列表持有。
export function dedupeKey(base: string, seen: Map<string, number>): string {
  const n = (seen.get(base) ?? 0) + 1;
  seen.set(base, n);
  return n === 1 ? base : `${base}-${n}`;
}

// 段key：段首消息内容签名 + 同线程内相同签名已出现次序（第二次起 -2），
// 恒为 [a-z0-9-] 安全串；seg 可以是 splitSegs 的段对象或段首下标。
// 残余局限：内容完全相同的段首删掉其一后次序重编号，无法靠内容区分本就相同的两段。
export function segKey(msgs: Message[], seg: SegLike | number): string {
  const headIdx = typeof seg === "number" ? seg : (seg.userIdx ?? seg.start ?? 0);
  const head = msgs[headIdx];
  const base = head ? msgSig(head) : `m-${hashStr("")}`;
  let prior = 0;
  for (let i = 0; i < headIdx; i++) {
    if (msgs[i] && msgSig(msgs[i]) === base) prior++;
  }
  return prior === 0 ? base : `${base}-${prior + 1}`;
}
