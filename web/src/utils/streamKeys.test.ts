import { describe, expect, test } from "bun:test";
import type { Block, Message } from "../types";
import { blockSig, hashStr, liveKey, msgSig, segKey, tailKey } from "./streamKeys";

// 回归：BlockStream 曾两子共用 key={thread.id}，选中谁 console 就刷谁的 duplicate key（th_111/th_112）。
describe("streamKeys", () => {
  test("同一 Thread 两个 SubThread key 互异（修前都是 thread.id，Set 去重即露馅）", () => {
    for (const id of ["th_111", "th_112"]) {
      expect(liveKey(id)).not.toBe(tailKey(id));
    }
  });

  test("切 Thread 两者都变（保留原来 key 跟 thread 走的重挂语义）", () => {
    expect(liveKey("th_111")).not.toBe(liveKey("th_112"));
    expect(tailKey("th_111")).not.toBe(tailKey("th_112"));
  });
});

function blk(p: Partial<Block>): Block {
  return { Kind: "text", Text: "", ToolID: "", Name: "", Args: "", IsErr: false, ...p };
}
const user = (t: string, extra: Block[] = []): Message => ({ Role: "user", Blocks: [blk({ Kind: "text", Text: t }), ...extra] });
const assistant = (blocks: Block[]): Message => ({ Role: "assistant", Blocks: blocks });

describe("content sig keys", () => {
  test("hashStr 确定性：同输入同输出，异输入异输出，恒 8 位小写十六进制", () => {
    expect(hashStr("hello")).toBe(hashStr("hello"));
    expect(hashStr("hello")).not.toBe(hashStr("hellp"));
    expect(hashStr("hello")).not.toBe(hashStr("hello "));
    expect(hashStr("")).toMatch(/^[0-9a-f]{8}$/);
    expect(hashStr("中文长文本正文")).toBe(hashStr("中文长文本正文"));
  });

  test("blockSig ToolID 分支：toolcall 优先全局唯一 ToolID，与正文/参数无关、与位置无关", () => {
    const a = blk({ Kind: "toolcall", ToolID: "call_1", Name: "read", Text: "x", Args: "{}" });
    const b = blk({ Kind: "toolcall", ToolID: "call_1", Name: "read", Text: "y", Args: "{\"a\":1}" });
    const c = blk({ Kind: "toolcall", ToolID: "call_2", Name: "read" });
    expect(blockSig(a)).toBe("tool-call_1");
    expect(blockSig(a)).toBe(blockSig(b));
    expect(blockSig(a)).not.toBe(blockSig(c));
  });

  test("blockSig 内容分支：text 同前缀不同后缀签名不同（全量哈希防碰撞）", () => {
    expect(blockSig(blk({ Kind: "text", Text: "prefix-A" }))).not.toBe(
      blockSig(blk({ Kind: "text", Text: "prefix-B" })),
    );
    expect(blockSig(blk({ Kind: "text", Text: "same" }))).toBe(blockSig(blk({ Kind: "text", Text: "same" })));
  });

  test("blockSig compact 分支纳入本地归档元数据：文本相同但归档路径/版本/帧数/省略字符数不同须异签", () => {
    const base: NonNullable<Block["Compact"]> = {
      mode: "local",
      before: 10,
      after: 2,
      at: "2026-12-23T10:00:00Z",
      archivePath: "archive/th_1/v1.json",
      version: 1,
      frames: 3,
      omittedChars: 100,
    };
    const mk = (patch: Partial<NonNullable<Block["Compact"]>>): Block =>
      blk({ Kind: "compact", Text: "归档说明", Compact: { ...base, ...patch } });
    const sig = blockSig(mk({}));
    expect(sig).toBe(blockSig(mk({})));
    expect(sig).not.toBe(blockSig(mk({ archivePath: "archive/th_1/v2.json" })));
    expect(sig).not.toBe(blockSig(mk({ version: 2 })));
    expect(sig).not.toBe(blockSig(mk({ frames: 4 })));
    expect(sig).not.toBe(blockSig(mk({ omittedChars: 200 })));
  });

  test("msgSig：内容相同签名相同，角色不同签名不同", () => {
    expect(msgSig(user("hi"))).toBe(msgSig(user("hi")));
    expect(msgSig(user("hi"))).not.toBe(msgSig(assistant([blk({ Kind: "text", Text: "hi" })])));
  });

  test("segKey 同签名消歧：同线程第二段相同段首加 -2 后缀，首段无后缀，皆 [a-z0-9-] 安全", () => {
    const msgs: Message[] = [user("hi"), assistant([blk({ Kind: "text", Text: "A" })]), user("hi"), assistant([blk({ Kind: "text", Text: "B" })])];
    const s0 = segKey(msgs, { userIdx: 0, start: 0, end: 2 });
    const s1 = segKey(msgs, { userIdx: 2, start: 2, end: 4 });
    expect(s1).toBe(`${s0}-2`);
    expect(s0).toMatch(/^[a-z0-9-]+$/);
    expect(s1).toMatch(/^[a-z0-9-]+$/);
  });

  test("头部平移不变：删掉首条 compact 后同一段 segKey 相等（userIdx 已平移）", () => {
    const compactMsg = (): Message => ({
      Role: "user",
      Blocks: [blk({ Kind: "compact", Text: "摘要", Compact: { mode: "auto", before: 10, after: 2 } })],
    });
    const orig: Message[] = [compactMsg(), user("问题一"), assistant([blk({ Kind: "text", Text: "答一" })]), user("问题二")];
    const shifted: Message[] = [user("问题一"), assistant([blk({ Kind: "text", Text: "答一" })]), user("问题二")];
    // 段首在 orig 为下标 1（问题一）、shifted 为 0；内容签名须相等，下标平移不漂。
    expect(segKey(shifted, { userIdx: 0, start: 0, end: 2 })).toBe(segKey(orig, { userIdx: 1, start: 1, end: 3 }));
    expect(segKey(shifted, { userIdx: 2, start: 2, end: 3 })).toBe(segKey(orig, { userIdx: 3, start: 3, end: 4 }));
  });
});
