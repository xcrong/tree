import { describe, expect, test } from "bun:test";
import {
  setValidEfforts,
  THINKING_LEVELS,
  profileThinkingOptions,
  thinkingOptionsForModel,
  resolveThinkingEffort,
  modelThinkingOptions,
  thinkingLabel,
} from "./thinking";

describe("setValidEfforts 由后端白名单构建档位表", () => {
  test("后端下发列表重建 THINKING_LEVELS（off/none 互斥、on 不进表、空串与大小写归一）", () => {
    try {
      setValidEfforts(["", "OFF", "none", "on", "minimal", "HIGH", "custom"]);
      expect([...THINKING_LEVELS]).toEqual(["off", "minimal", "high", "custom"]);
      expect(thinkingLabel("off")).toBe("关闭");
    } finally {
      setValidEfforts();
    }
  });

  test("真源形状与后端 domain.ValidEfforts 一致时，档位表不含自动空串", () => {
    try {
      setValidEfforts(["", "off", "none", "on", "minimal", "low", "medium", "high", "xhigh", "max"]);
      expect([...THINKING_LEVELS]).toEqual(["off", "minimal", "low", "medium", "high", "xhigh", "max"]);
    } finally {
      setValidEfforts();
    }
  });

  test("下发缺省回落首屏占位（无空串）", () => {
    setValidEfforts(undefined);
    expect([...THINKING_LEVELS]).toEqual(["off", "minimal", "low", "medium", "high", "xhigh", "max"]);
  });
});

describe("thinkingOptionsForModel", () => {
  test("档案优先：原样透传显式档位，不前置自动", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["low", "high"]);
    expect(opts.map((o) => o.value)).toEqual(["low", "high"]);
  });

  test("发现档位：含关闭（发现首个关语义），去重保序，不前置自动", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["low", "off", "low", "high"] }],
      "m1",
    );
    expect(opts.map((o) => o.value)).toEqual(["off", "low", "high"]);
    expect(opts[0].label).toBe("关闭");
  });

  test("发现档位含 none：以 none 为关，不另加 off", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["none", "high"] }],
      "m1",
    );
    expect(opts.map((o) => o.value)).toEqual(["none", "high"]);
    expect(opts[0].label).toBe("关闭");
  });

  test("档案大小写/off-none 去重归一：Off 与 NONE 只留首个", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["Off", "NONE", "High"]);
    expect(opts.map((o) => o.value)).toEqual(["off", "high"]);
  });

  test("发现档位大小写归一：None 与 OFF 按首个保留（关语义互斥）", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["None", "OFF", "High"] }],
      "m1",
    );
    expect(opts.map((o) => o.value)).toEqual(["none", "high"]);
  });

  test("档案空回落发现档位（无发现关语义补 off）", () => {
    const opts = thinkingOptionsForModel(
      [{ model: "m1", reasoning: true, reasoningLevels: ["low"] }],
      "m1",
      [],
    );
    expect(opts.map((o) => o.value)).toEqual(["off", "low"]);
  });

  test("无发现数据回落后端下发档位表（无空串）", () => {
    expect(thinkingOptionsForModel(undefined, "m1").map((o) => o.value)).toEqual([...THINKING_LEVELS]);
    expect(thinkingOptionsForModel([{ model: "m2", reasoning: false }], "m1").map((o) => o.value)).toEqual([
      ...THINKING_LEVELS,
    ]);
    expect(
      thinkingOptionsForModel([{ model: "m1", reasoning: true, reasoningLevels: [] }], "m1").map((o) => o.value),
    ).toEqual([...THINKING_LEVELS]);
  });
});

describe("resolveThinkingEffort 显式解析", () => {
  test("存量值命中档位表原样保留", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["low", "high"]);
    expect(resolveThinkingEffort(opts, "high")).toBe("high");
  });

  test("空/档案外值落到档案默认首档（不显示自动、不合成脏项）", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["low", "high"]);
    expect(resolveThinkingEffort(opts, "")).toBe("low");
    expect(resolveThinkingEffort(opts, "xhigh")).toBe("low");
  });

  test("大小写/空格归一到档位值", () => {
    const opts = thinkingOptionsForModel(undefined, "m1", ["low", "high"]);
    expect(resolveThinkingEffort(opts, " HIGH ")).toBe("high");
  });

  test("无选项回空串", () => {
    expect(resolveThinkingEffort([], "high")).toBe("");
  });
});

describe("modelThinkingOptions", () => {
  test("取供应商档案对应模型档位，缺失回落档位表", () => {
    const providers = [{ id: "p", current: true, modelProfiles: [{ id: "m1", thinkingOptions: ["low", "max"] }] }];
    expect(modelThinkingOptions(providers, "p", "m1").map((o) => o.value)).toEqual(["low", "max"]);
    expect(modelThinkingOptions(providers, "p", "m2").map((o) => o.value)).toEqual([...THINKING_LEVELS]);
    expect(modelThinkingOptions(providers, "nope", "m1").map((o) => o.value)).toEqual([...THINKING_LEVELS]);
  });
});

describe("profileThinkingOptions", () => {
  test("精确匹配取档位，缺失回 undefined", () => {
    expect(profileThinkingOptions([{ id: "m1", thinkingOptions: ["low"] }], "m1")).toEqual(["low"]);
    expect(profileThinkingOptions([{ id: "m1", thinkingOptions: ["low"] }], "m2")).toBeUndefined();
    expect(profileThinkingOptions([], "m1")).toBeUndefined();
  });
});
