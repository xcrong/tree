import { describe, expect, test } from "bun:test";
import { EMPTY_FORM, EMPTY_PROFILE, parseTokenCount, validateProviderForm, type FormState } from "./providerUtils";

const form = (over: Partial<FormState> = {}): FormState => ({
  ...EMPTY_FORM,
  id: "mine",
  kind: "chat",
  baseUrl: "https://api.example.com/v1",
  apiKey: "sk-test",
  profiles: [{ ...EMPTY_PROFILE, id: "m1" }],
  ...over,
});

describe("parseTokenCount 手填 token 数", () => {
  test("纯数字/千分位/k/m 后缀", () => {
    expect(parseTokenCount("")).toBeUndefined();
    expect(parseTokenCount("300000")).toBe(300000);
    expect(parseTokenCount("128,000")).toBe(128000);
    expect(parseTokenCount("128k")).toBe(128000);
    expect(parseTokenCount("1m")).toBe(1000000);
    expect(parseTokenCount("1.5m")).toBe(1500000);
  });
  test("非法回 null（0/负数/乱填）", () => {
    expect(parseTokenCount("0")).toBeNull();
    expect(parseTokenCount("-5")).toBeNull();
    expect(parseTokenCount("abc")).toBeNull();
    expect(parseTokenCount("12x")).toBeNull();
  });
});

describe("validateProviderForm 即时校验", () => {
  test("合法表单无错误", () => {
    const r = validateProviderForm(form(), "secret", { isEditing: false, existingIds: ["other"] });
    expect(r.errors).toEqual([]);
  });
  test("重名/地址格式/密钥缺失逐字段报", () => {
    const r = validateProviderForm(
      form({ id: "other", baseUrl: "api.example.com", apiKey: "" }),
      "secret",
      { isEditing: false, existingIds: ["other"] },
    );
    expect(r.errors.map((e) => e.field)).toEqual(["id", "baseUrl", "key"]);
  });
  test("密钥填在别的页签会被拦（防静默丢 key）", () => {
    const r = validateProviderForm(form(), "env", { isEditing: false });
    expect(r.errors.some((e) => e.field === "key")).toBe(true);
  });
  test("编辑时三项全空=保持原 key，不报错", () => {
    const r = validateProviderForm(form({ apiKey: "" }), "secret", { isEditing: true });
    expect(r.errors).toEqual([]);
  });
  test("环境变量名格式", () => {
    const r = validateProviderForm(form({ apiKey: "", apiKeyEnv: "1BAD-NAME" }), "env", { isEditing: false });
    expect(r.errors.some((e) => e.field === "key")).toBe(true);
  });
  test("档案重复/缺端点/数字非法定位到档案下标", () => {
    const r = validateProviderForm(
      form({
        kind: "",
        profiles: [
          { ...EMPTY_PROFILE, id: "m1" },
          { ...EMPTY_PROFILE, id: "m1", kind: "chat", contextTokens: "abc" },
        ],
      }),
      "secret",
      { isEditing: false },
    );
    expect(r.errors).toContainEqual(expect.objectContaining({ field: "profileKind", profileIdx: 0 }));
    expect(r.errors).toContainEqual(expect.objectContaining({ field: "profileId", profileIdx: 1 }));
    expect(r.errors).toContainEqual(expect.objectContaining({ field: "contextTokens", profileIdx: 1 }));
  });
  test("输出上限大于上下文只警告不拦", () => {
    const r = validateProviderForm(
      form({ profiles: [{ ...EMPTY_PROFILE, id: "m1", contextTokens: "32k", maxOutputTokens: "128k" }] }),
      "secret",
      { isEditing: false },
    );
    expect(r.errors).toEqual([]);
    expect(r.warnings).toHaveLength(1);
  });
});
