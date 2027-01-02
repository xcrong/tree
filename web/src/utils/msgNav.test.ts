import { describe, expect, test } from "bun:test";
import type { Block, Message } from "../types";
import { atScrollBottom, buildMsgNavItems, navJumpOffset, navRailBand, pickActiveNavId, readingLineOffset } from "./msgNav";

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

// 回归：旧 IntersectionObserver 只认「视口顶 30% 带里最靠上那段」且 rect 只在进出带那一刻刷新，
// 滚动中高亮滞留在上一段（读着下一段了高亮还挂在上一段）。现按「阅读线跨到哪段」定。
describe("pickActiveNavId 阅读线所在段", () => {
  const segs = [
    { id: "A", top: -400, bottom: 200 },
    { id: "B", top: 216, bottom: 700 },
    { id: "C", top: 716, bottom: 1200 },
  ];

  test("线跨过哪段就高亮哪段（下一段露头但未到阅读线时不抢高亮）", () => {
    expect(pickActiveNavId(segs, 150)).toBe("A");
    expect(pickActiveNavId(segs, 699)).toBe("B");
    // 段下缘不算跨界（[top, bottom) 半开区间）：线正好在 B 底线上时仍归 B，越过空隙到 C 上沿才翻
    expect(pickActiveNavId(segs, 700)).toBe("B");
    expect(pickActiveNavId(segs, 716)).toBe("C");
  });

  test("线落在段间空隙/尾部留白时退到线之上最近一段", () => {
    expect(pickActiveNavId(segs, 208)).toBe("A");
    expect(pickActiveNavId(segs, 5000)).toBe("C");
  });

  test("线在首段之上（滑到最顶）取首段；空目录返回 null", () => {
    expect(pickActiveNavId([{ id: "A", top: 300, bottom: 900 }], 100)).toBe("A");
    expect(pickActiveNavId([], 100)).toBeNull();
  });

  // 回归：滚到底时末段撑不到阅读线（刚发送、回答还没落盘进 seg，只有用户气泡），
  // 不特判就一直亮上一条 prompt——老板报的「高亮不跟当前阅读」的同一观感。
  test("已滚到底取末段（哪怕末段整段落在阅读线之下）", () => {
    const segs = [
      { id: "A", top: -900, bottom: -300 },
      { id: "B", top: -300, bottom: 120 },
      { id: "C", top: 136, bottom: 190 }, // 短末段：100px 阅读线在它下方
    ];
    expect(pickActiveNavId(segs, 100)).toBe("B");
    expect(pickActiveNavId(segs, 100, true)).toBe("C");
    expect(pickActiveNavId([], 100, true)).toBeNull();
  });
});

describe("atScrollBottom 到底判定", () => {
  test("贴合极限/内容不足一屏算到底，差几 px 之外不算", () => {
    expect(atScrollBottom(200, 1000, 800)).toBe(true);
    expect(atScrollBottom(199, 1000, 800)).toBe(true);
    expect(atScrollBottom(150, 1000, 800)).toBe(false);
    expect(atScrollBottom(0, 500, 800)).toBe(true);
  });
});

describe("readingLineOffset / navJumpOffset 跳转落点", () => {
  test("阅读线在视口上 1/3", () => {
    expect(readingLineOffset(900)).toBe(300);
    expect(readingLineOffset(1000)).toBe(333);
    expect(readingLineOffset(0)).toBe(0);
  });

  test("高段贴顶落（12px），短段落到底缘刚越过阅读线——无论长短，落点都在阅读线内", () => {
    const line = readingLineOffset(900);
    expect(navJumpOffset(800, line)).toBe(12);
    expect(navJumpOffset(300, line)).toBe(12);
    // 短段（撑不到阅读线）：落到阅读线上沿，否则高亮立刻被相邻段抢走
    for (const h of [40, 100, 288]) {
      const off = navJumpOffset(h, line);
      expect(off <= line && off + h > line).toBe(true);
    }
  });
});

// 回归：带曾吃尾输入的视口位置（tailTop），那玩意每滚一帧都在变 → fixed 目录被拖着随界面一起滚。
// 现在只吃「流尾余量」（尾输入块高 + 块底到内容底的留白）：它最靠上也就到视口底往上这个数，
// 按余量留白即永不被压住，且与滚动无关。
describe("navRailBand 目录可用竖向带（按流尾余量留白）", () => {
  const view = { top: 100, height: 800 };

  test("量不到尾输入（null）：退回整段视口（中心 = 视口中心，60% 高上限）", () => {
    expect(navRailBand(view, null)).toEqual({ top: 500, height: 480 });
  });

  test("按余量留白：带 = 视口顶..(视口底 - 余量)，中心居中、高不超带高与 60% 上限", () => {
    // T=300：带 800-300=500 → 中心 100+250；高 min(500,480)=480
    expect(navRailBand(view, 300)).toEqual({ top: 350, height: 480 });
    // T=700：带 100 → 高 100（小于 60% 上限）
    expect(navRailBand(view, 700)).toEqual({ top: 150, height: 100 });
    // T 超过视口（草稿写得很长）：带 0，目录高度 0（隐藏）
    expect(navRailBand(view, 900)).toEqual({ top: 100, height: 0 });
  });
});
