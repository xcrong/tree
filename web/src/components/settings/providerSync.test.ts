import { describe, expect, test } from "bun:test";
import type { ModelDetailDTO, ModelProfileDTO } from "../../types";
import { detailToDTO, planUpstreamSync, refreshExistingVision } from "./providerUtils";

const detail = (over: Partial<ModelDetailDTO> & { model: string }): ModelDetailDTO => ({
  reasoning: false,
  ...over,
});

describe("planUpstreamSync 用上游覆盖本地档案", () => {
  // 锁 bug：供应商侧删了模型，本地档案还留着 → 选择器里能选，一调用就报错。
  test("上游已无的本地档案被移除，且计入 gone", () => {
    const existing: ModelProfileDTO[] = [{ id: "gone-1" }, { id: "alive", kind: "chat" }];
    const plan = planUpstreamSync(existing, ["alive", "brand-new"], ["alive", "brand-new"], [], "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["alive", "brand-new"]);
    expect(plan.gone).toEqual(["gone-1"]);
    expect(plan.dropped).toEqual([]);
    expect(plan.added).toEqual(["brand-new"]);
  });

  test("取消勾选的上游模型不写入（计入 dropped，不算 gone）", () => {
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
    // 供应商默认 kind 非空 → 跟随默认，不拦。
    expect(planUpstreamSync([], ["m1"], ["m1"], [], "chat").needKind).toEqual([]);
  });

  test("勾选里有上游已无的残留 ID 时不写入；重复上游 ID 只留一份", () => {
    const plan = planUpstreamSync([], ["a", "a"], ["a", "ghost"], [], "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["a"]);
  });
});

describe("发现详情 vision 由后端下发", () => {
  test("后端 vision=true → 新增档案自动 vision=true", () => {
    const dto = detailToDTO(
      detail({ model: "v1", vision: true, inputModalities: [" text ", " IMAGE "] }),
      "chat",
    );
    expect(dto.vision).toBe(true);
  });

  test("仅带 inputModalities 而无 vision 时不复算（旧后端缺字段不误判）", () => {
    const dto = detailToDTO(detail({ model: "v1", inputModalities: ["image"] }), "chat");
    expect(dto.vision).not.toBe(true);
  });

  test("vision 缺失/为 false → 不标 vision", () => {
    for (const over of [{}, { vision: false, inputModalities: ["text", "video"] }, { inputModalities: ["text"] }]) {
      const dto = detailToDTO(detail({ model: "t1", ...over }), "chat");
      expect(dto.vision).not.toBe(true);
    }
  });

  test("已有档案旧 vision=false 按最新发现结果刷新为 true，未选模型不写入", () => {
    const existing: ModelProfileDTO[] = [
      { id: "a", kind: "chat", vision: false },
      { id: "b", kind: "chat", vision: false },
    ];
    const ds = [
      detail({ model: "a", vision: true }),
      detail({ model: "b", vision: true }),
      detail({ model: "c", vision: true }),
    ];
    const plan = planUpstreamSync(existing, ["a", "b", "c"], ["a", "c"], ds, "chat");
    expect(plan.profiles.map((p) => p.id)).toEqual(["a", "c"]);
    expect(plan.profiles[0].vision).toBe(true);
    expect(plan.profiles[1].vision).toBe(true);
    expect(plan.dropped).toEqual(["b"]);
  });

  test("单独拉取时只刷新已有档案 vision，不新增模型且未知详情保留原值", () => {
    const profiles: ModelProfileDTO[] = [
      { id: "known", vision: false, contextTokens: 123 },
      { id: "unknown", vision: true, thinkingOptions: ["high"] },
    ];
    const refreshed = refreshExistingVision(profiles, [
      detail({ model: "known", vision: true }),
      detail({ model: "new-upstream", vision: true }),
    ]);
    expect(refreshed).toEqual([
      { id: "known", vision: true, contextTokens: 123 },
      { id: "unknown", vision: true, thinkingOptions: ["high"] },
    ]);
  });

  test("已有档案在最新发现无 vision 时清除旧 vision", () => {
    const plan = planUpstreamSync(
      [{ id: "a", kind: "chat", vision: true }],
      ["a"],
      ["a"],
      [detail({ model: "a", vision: false, inputModalities: ["text", "video"] })],
      "chat",
    );
    expect(plan.profiles[0].vision).not.toBe(true);
  });
});
