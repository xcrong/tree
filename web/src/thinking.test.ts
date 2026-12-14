import { describe, expect, test } from "bun:test";
import { THINKING_OPTIONS, profileThinkingOptions, thinkingOptionsForModel } from "./thinking";

describe("thinkingOptionsForModel", () => {
  test("档案优先：原样透传，仅前置自动（不强制 off）", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["low", "high"]);
    expect(opts.map((o) => o.value)).toEqual(["", "low", "high"]);
    expect(opts[0].label).toBe("自动");
  });

  test("发现档位：含自动/关闭，去重保序", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["low", "off", "low", "high"] }],
      "m1",
    );
    expect(opts.map((o) => o.value)).toEqual(["", "off", "low", "high"]);
    expect(opts[0].label).toBe("自动");
    expect(opts[1].label).toBe("关闭");
  });

  test("发现档位含 none：以 none 为关，不另加 off", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["none", "high"] }],
      "m1",
    );
    expect(opts.map((o) => o.value)).toEqual(["", "none", "high"]);
    expect(opts[1].label).toBe("关闭");
  });

  test("档案大小写/off-none 去重归一：Off 与 none 只留首个", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["Off", "NONE", "High"]);
    expect(opts.map((o) => o.value)).toEqual(["", "off", "high"]);
  });

  test("发现档位大小写归一：None 与 OFF 按首个保留（关语义互斥）", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["None", "OFF", "High"] }],
      "m1",
    );
    // 首个关语义（None→none）保留，后续 OFF 互斥丢弃；High 归一小写。
    expect(opts.map((o) => o.value)).toEqual(["", "none", "high"]);
  });

  test("发现档位关语义互斥：含 none 时不另加 off", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["none", "high"] }],
      "m1"
    );
    expect(opts.map((o) => o.value)).toEqual(["", "none", "high"]);
  });

  test("档案空回落发现档位", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["low"] }],
      "m1",
      [],
    );
    expect(opts.map((o) => o.value)).toEqual(["", "off", "low"]);
  });

  test("无发现数据回落内置表", () => {
    expect(thinkingOptionsForModel(undefined, "m1")).toEqual(THINKING_OPTIONS);
    expect(thinkingOptionsForModel([{ model: "m2", reasoning: false }], "m1")).toEqual(THINKING_OPTIONS);
    expect(
      thinkingOptionsForModel([{ model: "m1", reasoning: true, reasoningLevels: [] }], "m1"),
    ).toEqual(THINKING_OPTIONS);
  });
});

describe("profileThinkingOptions", () => {
  test("精确匹配取档位，缺失回 undefined", () => {
    expect(
      profileThinkingOptions([{ id: "m1", thinkingOptions: ["low"] }], "m1"),
    ).toEqual(["low"]);
    expect(profileThinkingOptions([{ id: "m1", thinkingOptions: ["low"] }], "m2")).toBeUndefined();
    expect(profileThinkingOptions([], "m1")).toBeUndefined();
  });
});
