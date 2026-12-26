import { describe, expect, test } from "bun:test";
import type { BackendState } from "../types";
import { backendDotCls, backendIsIdle } from "./backendStatus";

const ALL_STATES: BackendState[] = ["idle", "notice", "connecting", "busy", "retry", "paused", "failed", "offline"];

// 缺陷锁定：旧实现是三条文案正则（/paused|suspended|已暂停|已挂起/ 等）套在底栏展示文案上，
// 文案一改（加英文 i18n 后必改）灯色就错。判定改成只认显式 backendState：
// 下面「文案与灯色解耦」用例在旧正则实现下必挂（旧实现按文本给出 ok/off/err 随文案变）。
describe("backendDotCls 灯色只认 backendState", () => {
  test("同一 state 在任意文案下灯色相同", () => {
    const texts = [
      "connected（/api）",
      "connected (/api)",
      "Failed",
      "错误",
      "失败",
      "已暂停",
      "Paused",
      "已挂起",
      "Suspended",
      "running…",
      "tool: exec",
      "重试中 1/20（0.5 秒后）",
      "",
      "乱写 paused running error 失败 retry cancelled attempt",
    ];
    for (const state of ALL_STATES) {
      const expected = backendDotCls({ backendState: state, backend: "—" }, true);
      for (const backend of texts) {
        expect(backendDotCls({ backendState: state, backend }, true)).toBe(expected);
      }
    }
  });

  test("四色映射：停态灰、失败/不可达红、忙/重试蓝、空闲/连接中绿", () => {
    const dot = (state: BackendState, backend = "—") => backendDotCls({ backendState: state, backend }, true);
    expect(dot("idle")).toBe("ok");
    expect(dot("notice")).toBe("ok");
    expect(dot("connecting")).toBe("ok");
    expect(dot("busy")).toBe("busy");
    expect(dot("retry")).toBe("busy");
    expect(dot("paused")).toBe("off");
    expect(dot("failed")).toBe("err");
    expect(dot("offline")).toBe("err");
  });

  // 「已压缩：…」这类完成反馈带文案：归 idle 会被底栏 !isIdle 条件吞掉文案（旧实现绿点+文案可见）。
  test("notice 是带文案的绿点态：灯 ok 且不算空闲（文案可见）", () => {
    expect(backendIsIdle("idle")).toBe(true);
    expect(backendIsIdle("notice")).toBe(false);
    expect(backendDotCls({ backendState: "notice", backend: "已压缩：local 10 → 3 条" }, true)).toBe("ok");
  });

  test("live=false（供应商列表还没拉到）一律灰，与 state 无关", () => {
    for (const state of ALL_STATES) {
      expect(backendDotCls({ backendState: state, backend: "connected（/api）" }, false)).toBe("off");
    }
  });

  // 旧正则实现按文案给出：此处每条都要求「state 压过文案」，旧实现必挂。
  test("state 压过文案：failed 配英文/中文/乱写都 err，paused 配译文都 off，idle 不因文案含 paused 变 off", () => {
    expect(backendDotCls({ backendState: "failed", backend: "Failed" }, true)).toBe("err");
    expect(backendDotCls({ backendState: "failed", backend: "错误" }, true)).toBe("err");
    // 文案看着像 connected 也不改灯色（旧正则必给 ok）。
    expect(backendDotCls({ backendState: "failed", backend: "connected（/api）" }, true)).toBe("err");
    expect(backendDotCls({ backendState: "paused", backend: "Paused" }, true)).toBe("off");
    expect(backendDotCls({ backendState: "paused", backend: "已暂停" }, true)).toBe("off");
    // 旧正则看到文案含 paused 就判灰；idle 必须仍是绿。
    expect(backendDotCls({ backendState: "idle", backend: "paused 已暂停" }, true)).toBe("ok");
    expect(backendDotCls({ backendState: "idle", backend: "connected（/api）" }, true)).toBe("ok");
    // busy 与 retry 同色但文案各异：不靠文案里的 "重试"/"tool:" 才变蓝。
    expect(backendDotCls({ backendState: "busy", backend: "running…" }, true)).toBe("busy");
    expect(backendDotCls({ backendState: "retry", backend: "拿不准的提示" }, true)).toBe("busy");
    // offline 文案被翻成英文也仍是红（旧正则只认中文「不可达」和英文 unreachable）。
    expect(backendDotCls({ backendState: "offline", backend: "Backend unreachable" }, true)).toBe("err");
  });
});
