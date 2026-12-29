import { describe, expect, test } from "bun:test";
import type { ModelDetailDTO, ModelProfileDTO } from "../../types";
import {
  detailToDTO,
  detailVision,
  humanKeySource,
  mergePickSelection,
  planUpstreamSync,
  previewOutcome,
} from "./providerUtils";

const detail = (over: Partial<ModelDetailDTO> & { model: string }): ModelDetailDTO => ({
  reasoning: false,
  ...over,
});

describe("planUpstreamSync 按勾选增删，上游未返回默认保留", () => {
  test("上游已无的本地档案默认保留，按原顺序追加在勾选行后；显式 removed 才删", () => {
    const gone1: ModelProfileDTO = { id: "gone-1", contextTokens: 1234 };
    const gone2: ModelProfileDTO = { id: "gone-2" };
    const alive: ModelProfileDTO = { id: "alive", kind: "chat" };
    const existing = [gone1, alive, gone2];
    const plan = planUpstreamSync(existing, ["alive", "brand-new"], ["alive", "brand-new"], [], "chat");
    expect(plan.profiles).toEqual([alive, { id: "brand-new" }, gone1, gone2]);
    expect(plan.gone).toEqual(["gone-1", "gone-2"]);
    expect(plan.goneKept).toEqual(["gone-1", "gone-2"]);
    expect(plan.removedGone).toEqual([]);
    expect(plan.kept).toEqual(["alive"]);
    expect(plan.added).toEqual(["brand-new"]);
    expect(plan.dropped).toEqual([]);

    const explicit = planUpstreamSync(existing, ["alive", "brand-new"], ["alive", "brand-new"], [], "chat", ["gone-1"]);
    expect(explicit.profiles.map((p) => p.id)).toEqual(["alive", "brand-new", "gone-2"]);
    expect(explicit.removedGone).toEqual(["gone-1"]);
    expect(explicit.goneKept).toEqual(["gone-2"]);
  });

  test("取消勾选的上游模型仍移除（计入 dropped，不算 gone）", () => {
    const existing: ModelProfileDTO[] = [{ id: "a", kind: "chat" }, { id: "b", kind: "chat" }];
    const plan = planUpstreamSync(existing, ["a", "b"], ["a"], [], "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["a"]);
    expect(plan.dropped).toEqual(["b"]);
    expect(plan.gone).toEqual([]);
  });

  test("已配置且仍在上游的行原样保留（手调上限/档位不被发现值覆盖）", () => {
    const mine: ModelProfileDTO = { id: "a", kind: "chat", contextTokens: 1234, thinkingOptions: ["high"] };
    const plan = planUpstreamSync(
      [mine],
      ["a"],
      ["a"],
      [detail({ model: "a", contextTokens: 9999, reasoningLevels: ["low", "medium"] })],
      "chat",
    );
    expect(plan.profiles).toEqual([mine]);
    expect(plan.added).toEqual([]);
    expect(plan.kept).toEqual(["a"]);
  });

  test("新增行按发现值建档案：端点/上限/档位", () => {
    const plan = planUpstreamSync(
      [],
      ["m1"],
      ["m1"],
      [
        detail({
          model: "m1",
          nativeEndpoints: ["/v1/responses"],
          contextTokens: 200000,
          maxOutputTokens: 32000,
          reasoningLevels: ["low", "high"],
        }),
      ],
      "",
    );
    expect(plan.profiles).toEqual([
      { id: "m1", kind: "responses", contextTokens: 200000, maxOutputTokens: 32000, thinkingOptions: ["low", "high"] },
    ]);
    expect(plan.needKind).toEqual([]);
  });

  test("无发现详情时建最小 ID 行，缺端点格式记入 needKind", () => {
    const plan = planUpstreamSync([], ["m1"], ["m1"], [], "");
    expect(plan.profiles).toEqual([{ id: "m1" }]);
    expect(plan.needKind).toEqual(["m1"]);
    expect(planUpstreamSync([], ["m1"], ["m1"], [], "chat").needKind).toEqual([]);
  });

  test("勾选里有上游已无的残留 ID 时不写入；重复上游 ID 只留一份", () => {
    const plan = planUpstreamSync([], ["a", "a"], ["a", "ghost"], [], "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["a"]);
  });
});

describe("发现详情 vision 三态（由后端下发）", () => {
  test("detailVision 原样透传 true/false/undefined", () => {
    expect(detailVision(detail({ model: "v", vision: true }))).toBe(true);
    expect(detailVision(detail({ model: "v", vision: false }))).toBe(false);
    expect(detailVision(detail({ model: "v", inputModalities: ["image"] }))).toBeUndefined();
    expect(detailVision(undefined)).toBeUndefined();
  });

  test("新增档案按发现详情 vision 落 true / false / 不设", () => {
    expect(detailToDTO(detail({ model: "on", vision: true }), "chat").vision).toBe(true);
    expect(detailToDTO(detail({ model: "off", vision: false, inputModalities: ["text", "video"] }), "chat").vision).toBe(false);
    const unknown = detailToDTO(detail({ model: "unknown", inputModalities: ["image"] }), "chat");
    expect("vision" in unknown).toBe(false);
  });

  test("已配置行手调 vision（含 false）在 planUpstreamSync 后原样保留，不被发现详情覆盖", () => {
    const existing: ModelProfileDTO[] = [
      { id: "a", kind: "chat", vision: false },
      { id: "b", kind: "chat", vision: true },
      { id: "c", kind: "chat" },
    ];
    const ds = [
      detail({ model: "a", vision: true }),
      detail({ model: "b", vision: false }),
      detail({ model: "c", vision: true }),
      detail({ model: "d", vision: true }),
    ];
    const plan = planUpstreamSync(existing, ["a", "b", "c", "d"], ["a", "b", "c", "d"], ds, "chat");
    expect(plan.profiles).toEqual([
      { id: "a", kind: "chat", vision: false },
      { id: "b", kind: "chat", vision: true },
      { id: "c", kind: "chat" },
      { id: "d", kind: "chat", vision: true },
    ]);
    expect(plan.kept).toEqual(["a", "b", "c"]);
    expect(plan.added).toEqual(["d"]);
  });

  test("未选上游模型不写入", () => {
    const ds = [detail({ model: "a", vision: true }), detail({ model: "b", vision: true })];
    const plan = planUpstreamSync([], ["a", "b"], ["a"], ds, "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["a"]);
  });
});

describe("拉取勾选与预览文案", () => {
  test("mergePickSelection 首次全选；再次拉取只与本次上游求交，空勾选不重置", () => {
    expect(mergePickSelection(undefined, ["a", "b"])).toEqual(["a", "b"]);
    expect(mergePickSelection(["b", "old"], ["a", "b", "c"])).toEqual(["b"]);
    expect(mergePickSelection([], ["a", "b"])).toEqual([]);
  });

  test("上游 0 模型文案不出现「都已添加」", () => {
    const out = previewOutcome({ source: "upstream", models: [] });
    expect(out.ok).toBe(false);
    expect(out.error).toBe("");
    expect(out.note).toContain("空列表");
    expect(out.note).not.toContain("都已添加");
  });

  test("预览失败（source=configured 带已配置列表）必带 error 原文", () => {
    const out = previewOutcome({ source: "configured", models: ["a", "b"], error: "401 密钥失效" });
    expect(out.ok).toBe(false);
    expect(out.error).toContain("401 密钥失效");
    expect(previewOutcome({ source: "configured", models: [] }).error).not.toBe("");
    expect(previewOutcome({ source: "upstream", models: ["a"] })).toEqual({
      ok: true,
      error: "",
      note: "上游 1 个模型",
    });
  });

  test("humanKeySource 不暴露后端原始串", () => {
    expect(humanKeySource("api_key")).toBe("已配置密文 key");
    expect(humanKeySource("api_key_env:OPENAI_API_KEY")).toBe("环境变量 OPENAI_API_KEY");
    expect(humanKeySource("api_key_file:/etc/secrets/key")).toBe("密钥文件 /etc/secrets/key");
    expect(humanKeySource("none")).toBe("未配置 key");
    expect(humanKeySource(undefined)).toBe("未配置 key");
  });
});
