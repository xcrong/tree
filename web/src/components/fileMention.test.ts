import { describe, expect, test } from "bun:test";
import {
  filterFileCandidates,
  filterFileItems,
  formatFileInsert,
  splitFilePath,
  toFileItems,
} from "./fileMention";

describe("formatFileInsert", () => {
  test("前缀 @，末尾补一个空格", () => {
    expect(formatFileInsert("web/src/App.tsx")).toBe("@web/src/App.tsx ");
    expect(formatFileInsert("README.md")).toBe("@README.md ");
  });
});

describe("splitFilePath", () => {
  test("拆出文件名与目录", () => {
    expect(splitFilePath("web/src/App.tsx")).toEqual({ base: "App.tsx", dir: "web/src" });
    expect(splitFilePath("README.md")).toEqual({ base: "README.md", dir: "" });
  });
});

describe("toFileItems", () => {
  test("归一去空白、去重、空串丢弃", () => {
    const items = toFileItems([" a/b.ts ", "", "a/b.ts", "c.md"]);
    expect(items.map((i) => i.path)).toEqual(["a/b.ts", "c.md"]);
    expect(items[0]).toMatchObject({ insert: "@a/b.ts ", base: "b.ts", dir: "a" });
    expect(items[1]).toMatchObject({ insert: "@c.md ", base: "c.md", dir: "" });
  });
});

describe("filterFileCandidates", () => {
  const files = ["web/src/components/TailInput.tsx", "internal/input.go", "docs/input.md", "README.md"];

  test("空 query 原样返回（不排序不改内容）", () => {
    expect(filterFileCandidates(files, "")).toEqual(files);
    expect(filterFileCandidates(files, "  ")).toEqual(files);
  });

  test("大小写不敏感子串匹配", () => {
    expect(filterFileCandidates(files, "tailinput").map((p) => p)).toEqual(["web/src/components/TailInput.tsx"]);
    expect(filterFileCandidates(files, "INPUT").length).toBe(3);
  });

  test("basename 命中优先于只命中目录段，同档短路径在前", () => {
    const got = filterFileCandidates(files, "input");
    // TailInput.tsx 的 basename 含 input → 第一档；internal/input.go 也在 basename；
    // docs/input.md 同理。同档内按长度：最短的 docs/input.md 先。
    expect(got).toEqual([
      "docs/input.md",
      "internal/input.go",
      "web/src/components/TailInput.tsx",
    ]);
  });

  test("只命中目录段的排在 basename 命中之后", () => {
    const got = filterFileCandidates(files, "web");
    expect(got).toEqual(["web/src/components/TailInput.tsx"]);
    const mixed = filterFileCandidates(["web/x.ts", "src/web.ts"], "web");
    expect(mixed).toEqual(["src/web.ts", "web/x.ts"]);
  });

  test("无匹配返回空数组", () => {
    expect(filterFileCandidates(files, "zzz")).toEqual([]);
  });

  test("不修改传入数组", () => {
    const src = ["b.ts", "a.ts"];
    filterFileCandidates(src, "a");
    expect(src).toEqual(["b.ts", "a.ts"]);
  });
});

describe("filterFileItems", () => {
  test("过滤排序与 filterFileCandidates 一致且保留 insert", () => {
    const items = toFileItems(["web/src/App.tsx", "docs/app.md", "README.md"]);
    const got = filterFileItems(items, "app");
    expect(got.map((i) => i.path)).toEqual(["docs/app.md", "web/src/App.tsx"]);
    expect(got[0]?.insert).toBe("@docs/app.md ");
  });

  test("空 query 全量保留", () => {
    const items = toFileItems(["b.ts", "a.ts"]);
    expect(filterFileItems(items, "").map((i) => i.path)).toEqual(["b.ts", "a.ts"]);
  });
});
