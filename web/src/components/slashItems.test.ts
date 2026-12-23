import { describe, expect, test } from "bun:test";
import type { CommandInfo } from "../types";
import { resolveSlashItems, sliceSlashRange } from "./slashItems";

const CMDS: CommandInfo[] = [
  { name: "new", description: "新建同 Branch Thread" },
  { name: "compact", description: "压缩当前 Thread 上下文" },
  { name: "rename", description: "重命名当前 Thread" },
];

describe("resolveSlashItems 顶层", () => {
  test("空 query 返回全量，label/insert 带 /", () => {
    const items = resolveSlashItems(CMDS, "");
    expect(items.map((i) => i.name)).toEqual(["new", "compact", "rename"]);
    expect(items[0]).toMatchObject({ mode: "top", arg: "", label: "/new", insert: "/new", description: "新建同 Branch Thread" });
  });

  test("前缀过滤大小写不敏感", () => {
    expect(resolveSlashItems(CMDS, "NE").map((i) => i.name)).toEqual(["new"]);
    expect(resolveSlashItems(CMDS, "r").map((i) => i.name)).toEqual(["rename"]);
    expect(resolveSlashItems(CMDS, "zzz")).toEqual([]);
  });

  test("description 缺省归一空串", () => {
    const items = resolveSlashItems([{ name: "x" }], "");
    expect(items[0]?.description).toBe("");
  });

  test("结果截断 8 条", () => {
    const many: CommandInfo[] = Array.from({ length: 12 }, (_, i) => ({ name: `c${i}` }));
    const items = resolveSlashItems(many, "");
    expect(items).toHaveLength(8);
    expect(items.map((i) => i.name)).toEqual(["c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7"]);
  });

  test("非法字符早退（防 URL 误弹）", () => {
    expect(resolveSlashItems(CMDS, "foo/bar")).toEqual([]);
    expect(resolveSlashItems(CMDS, "https://x")).toEqual([]);
    expect(resolveSlashItems(CMDS, "中文")).toEqual([]);
    expect(resolveSlashItems(CMDS, "new x")).toEqual([]);
  });
});

describe("resolveSlashItems compact 二级", () => {
  test('"/compact " 空参进二级，label/insert 为子命令口径', () => {
    const items = resolveSlashItems(CMDS, "compact ");
    expect(items.map((i) => i.name)).toEqual(["snapshot", "local", "soft"]);
    expect(items[0]).toMatchObject({ mode: "compact", arg: "", label: "/compact snapshot", insert: "snapshot" });
    expect(items[1]).toMatchObject({ label: "/compact local", insert: "local" });
    expect(items[2]).toMatchObject({ label: "/compact soft", insert: "soft" });
  });

  test('"/compact so" 过滤到 soft，arg 记录参数段', () => {
    const items = resolveSlashItems(CMDS, "compact so");
    expect(items.map((i) => i.name)).toEqual(["soft"]);
    expect(items[0]?.arg).toBe("so");
  });

  test("compact 关键字与参数均大小写不敏感", () => {
    const items = resolveSlashItems(CMDS, "COMPACT SO");
    expect(items.map((i) => i.name)).toEqual(["soft"]);
    expect(items[0]?.arg).toBe("SO");
    expect(resolveSlashItems(CMDS, "Compact Sn").map((i) => i.name)).toEqual(["snapshot"]);
  });

  test("无匹配子命令返回空", () => {
    expect(resolveSlashItems(CMDS, "compact zz")).toEqual([]);
  });
});

describe("sliceSlashRange", () => {
  test("top 模式原样返回 range", () => {
    const item = resolveSlashItems(CMDS, "ne")[0]!;
    expect(sliceSlashRange({ from: 5, to: 8 }, item)).toEqual({ from: 5, to: 8 });
  });

  test("compact 模式只换参数段，保留 /compact 前缀", () => {
    const item = resolveSlashItems(CMDS, "compact so")[0]!;
    // range 覆盖 "/compact so" 全段（from 指向 /，to 指向末尾）
    expect(sliceSlashRange({ from: 10, to: 21 }, item)).toEqual({ from: 19, to: 21 });
  });

  test("compact 空参时替换范围为空段（from==to）", () => {
    const item = resolveSlashItems(CMDS, "compact ")[0]!;
    expect(sliceSlashRange({ from: 3, to: 12 }, item)).toEqual({ from: 12, to: 12 });
  });
});
