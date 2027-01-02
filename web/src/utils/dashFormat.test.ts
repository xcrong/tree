import { describe, expect, test } from "bun:test";
import { formatRunningFor, formatUsageCompact } from "./dashFormat";

describe("formatRunningFor", () => {
  const now = Date.parse("2027-01-02T13:00:00Z");
  test("缺失/非法 startedAt 回空串，不编造时长", () => {
    expect(formatRunningFor(undefined, now)).toBe("");
    expect(formatRunningFor("not-a-date", now)).toBe("");
  });
  test("分钟/小时口径", () => {
    expect(formatRunningFor("2027-01-02T12:59:30Z", now)).toBe("1分");
    expect(formatRunningFor("2027-01-02T12:56:00Z", now)).toBe("4分");
    expect(formatRunningFor("2027-01-02T12:00:00Z", now)).toBe("1时");
    expect(formatRunningFor("2027-01-02T10:35:00Z", now)).toBe("2时25分");
  });
});

describe("formatUsageCompact", () => {
  test("量级紧凑格式", () => {
    expect(formatUsageCompact(0)).toBe("0");
    expect(formatUsageCompact(999)).toBe("999");
    expect(formatUsageCompact(12_000)).toBe("12k");
    expect(formatUsageCompact(345_678)).toBe("345.7k");
    expect(formatUsageCompact(1_200_000)).toBe("1.2M");
    expect(formatUsageCompact(2_000_000)).toBe("2M");
  });
});
