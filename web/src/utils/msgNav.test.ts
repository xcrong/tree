import { describe, expect, test } from "bun:test";
import type { Block, Message } from "../types";
import { buildMsgNavItems } from "./msgNav";

// 回归：SubThread 回调落盘为 user + done 单块消息，splitSegs 照样给它切一段，
// 目录若只认 Role=user 就会给每条回调多加一条，label 取不到 text 只能回退「图片消息」
//（截图现场：一串“图片消息”混在真用户发言之间）。
function blk(p: Partial<Block>): Block {
  return { Kind: "text", Text: "", ToolID: "", Name: "", Args: "", IsErr: false, ...p };
}
const user = (blocks: Block[]): Message => ({ Role: "user", Blocks: blocks });
const assistant = (blocks: Block[] = []): Message => ({
  Role: "assistant",
  Blocks: blocks.length ? blocks : [blk({ Kind: "text", Text: "好的" })],
});
// SubThread 回调原文（backend BuildWakeCompleted 形状）：首行是完成提示，全文供模型消费、展示层默认只显首行。
const doneUser = (child: string): Message =>
  user([
    blk({
      Kind: "done",
      Name: child,
      Text: `SubThread ${child} (子任务) completed\n<subThreadResult id="${child}" status="completed">\n做完了\n</subThreadResult>`,
    }),
  ]);

describe("buildMsgNavItems", () => {
  test("SubThread 回调（user+done 单块）不进目录，真用户发言一条不少", () => {
    const msgs: Message[] = [
      user([blk({ Text: "我觉得我的仓库里这个stream block有问题" })]),
      assistant(),
      doneUser("th_177"),
      assistant(),
      user([blk({ Text: "请你帮我提交一下代码变更。" })]),
      assistant(),
      doneUser("th_178"),
      user([blk({ Text: "请继续推进" })]),
    ];
    const items = buildMsgNavItems(msgs);
    expect(items.map((it) => it.label)).toEqual([
      "我觉得我的仓库里这个stream blo…",
      "请你帮我提交一下代码变更。",
      "请继续推进",
    ]);
    // id 仍与正文段锚点对齐（seg-{segKey}），有发言的段一个不丢
    expect(items.every((it) => it.id.startsWith("seg-"))).toBe(true);
  });

  test("纯图用户消息仍进目录并回退「图片消息」，图文混发取首行 text", () => {
    const msgs: Message[] = [
      user([blk({ Kind: "image", Name: "att1", Args: "image/png", Text: "截图" })]),
      user([
        blk({ Text: "看这张图\n第二行" }),
        blk({ Kind: "image", Name: "att2", Args: "image/png" }),
      ]),
    ];
    expect(buildMsgNavItems(msgs).map((it) => it.label)).toEqual([
      "图片消息",
      "看这张图",
    ]);
  });

  test("派发指令（user+dispatch 单块，SubThread 首条）不进目录", () => {
    const msgs: Message[] = [
      user([blk({ Kind: "dispatch", Text: "实现某某功能" })]),
      assistant(),
    ];
    expect(buildMsgNavItems(msgs)).toEqual([]);
  });

  test("只有空白 text 块的消息不进目录；失败回调（done）同样不进", () => {
    const msgs: Message[] = [
      user([blk({ Text: "  \n " })]),
      user([blk({ Kind: "done", Name: "th_9", Text: "SubThread th_9 (x) failed\nboom" })]),
      user([blk({ Text: "真发言" })]),
    ];
    expect(buildMsgNavItems(msgs).map((it) => it.label)).toEqual(["真发言"]);
  });

  test("空历史 / 无真发言返回空数组", () => {
    expect(buildMsgNavItems([])).toEqual([]);
    expect(buildMsgNavItems([assistant()])).toEqual([]);
  });
});
