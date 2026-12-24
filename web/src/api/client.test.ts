import { describe, expect, spyOn, test } from "bun:test";
import { log } from "../log";
import type { CompactMeta } from "../types";
import { toBlock } from "./client";
import { toDefaultsInfo } from "./dto";

describe("toBlock compact 元数据", () => {
  test("local 模式不触发 enum_fallback，且透传本地归档元数据", () => {
    const warns: string[] = [];
    const spy = spyOn(log, "warn").mockImplementation((event: string, message: string) => {
      warns.push(`${event} ${message}`);
    });
    try {
      const b = toBlock({
        kind: "compact",
        text: "历史已本地归档（无 LLM），近期尾部原样保留。",
        compact: {
          mode: "local",
          before: 40,
          after: 6,
          at: "2026-12-23T10:00:00Z",
          archivePath: "archive/th_1/v2.json",
          version: 2,
          frames: 12,
          omittedChars: 987,
        },
      });
      expect(b.Kind).toBe("compact");
      expect(b.Compact).toEqual({
        mode: "local",
        before: 40,
        after: 6,
        at: "2026-12-23T10:00:00Z",
        archivePath: "archive/th_1/v2.json",
        version: 2,
        frames: 12,
        omittedChars: 987,
      } satisfies CompactMeta);
      expect(warns.some((w) => w.includes("api.enum_fallback") && w.includes("block.compact.mode:local"))).toBe(false);
      expect(warns).toEqual([]);
    } finally {
      spy.mockRestore();
    }
  });

  test("旧 snapshot 模式仍接受并透传 snapshotPath", () => {
    const b = toBlock({
      kind: "compact",
      text: "",
      compact: { mode: "snapshot", before: 10, after: 2, snapshotPath: "snap.json" },
    });
    expect(b.Compact).toEqual({ mode: "snapshot", before: 10, after: 2, snapshotPath: "snap.json" });
  });
});

describe("toDefaultsInfo 下发档位真源", () => {
  test("透传 validEfforts，缺字段时省略", () => {
    expect(toDefaultsInfo({ provider: "a", validEfforts: ["", "off", "high"] }).validEfforts).toEqual(["", "off", "high"]);
    expect(toDefaultsInfo({ provider: "a" }).validEfforts).toBeUndefined();
  });
});
