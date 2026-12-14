import { describe, expect, test } from "bun:test";
import { restoreScrollTop, scrollSlot } from "./hooks/useScrollMemory";

// 复现：Thread 末尾新建终端再切回 Thread，阅读位置回到开头。
// 切去终端/改动 Tab 时 .scroll 连同 BlockStream 一起卸载、切回是全新节点（scrollTop=0），
// 故恢复槽位须随 Tab 在场切换走 id → "" → id，恢复 effect 才会重跑并落回离开位置；
// 只认 threadId 变化时槽位恒为同一 id，回到 Thread 不触发任何恢复。
describe("切去终端 Tab 再切回，Thread 阅读位置不丢", () => {
  test("槽位随在场切换：离开清空、回来恢复同一 Thread", () => {
    const onThread = scrollSlot("T1", true);
    const onTerminal = scrollSlot("T1", false);
    const backOnThread = scrollSlot("T1", true);
    expect(onThread).toBe("T1");
    expect(onTerminal).toBe("");
    expect(backOnThread).toBe("T1");
    // 相邻两态必须不同：同值时 React 不重跑 effect，位置就停在新节点的 0
    expect(onTerminal).not.toBe(onThread);
    expect(backOnThread).not.toBe(onTerminal);
  });

  test("在终端 Tab 里切 Thread：槽位保持空，切回 Thread 才落到新 Thread", () => {
    expect(scrollSlot("T2", false)).toBe("");
    expect(scrollSlot("T2", true)).toBe("T2");
    expect(scrollSlot("", true)).toBe("");
  });

  test("离开时在末尾（贴底），切回仍在末尾而不是开头", () => {
    const memo = { top: 9000, gap: 0, at: 1 };
    expect(restoreScrollTop(memo, 9000)).toBe(9000);
    // 离开后内容继续生长，贴底按距底距离重贴到新底
    expect(restoreScrollTop(memo, 12000)).toBe(12000);
    // 距底 100px 内仍按 gap 重贴，不被拽到绝对旧位置
    expect(restoreScrollTop({ top: 8900, gap: 100, at: 1 }, 12000)).toBe(11900);
  });

  test("离开时停在历史中间，切回原绝对位置；无记忆的新 Thread 直接到底", () => {
    expect(restoreScrollTop({ top: 3000, gap: 5000, at: 1 }, 9000)).toBe(3000);
    // 内容变短时 clamp 到当前底，不越界
    expect(restoreScrollTop({ top: 3000, gap: 5000, at: 1 }, 2000)).toBe(2000);
    expect(restoreScrollTop(undefined, 9000)).toBe(9000);
  });
});
