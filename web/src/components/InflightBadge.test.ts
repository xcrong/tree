import { describe, expect, test } from "bun:test";
import { formatJobStart } from "./InflightBadge";

// 后台命令开始时间：后端下发 UTC RFC3339（bgjobs 里 StartedAt.UTC().Format(RFC3339)），
// 展示必须换成本机时区——曾直接正则截 ISO 串 T 后的时分秒，东八区把 UTC 当本地显示（差 8 小时）。
describe("formatJobStart", () => {
  test("按本机时区展示，不把 ISO 串里的 UTC 时分秒当本地时间", () => {
    const local = new Date();
    local.setHours(13, 40, 12, 0); // 今天本地 13:40:12（本地分量构造，跨时区恒当天）
    const iso = local.toISOString(); // 后端下发口径：UTC RFC3339
    expect(formatJobStart(iso)).toBe("开始 13:40");
  });

  test("缺失回 null，非法串原样截断兜底", () => {
    expect(formatJobStart(undefined)).toBeNull();
    expect(formatJobStart("")).toBeNull();
    expect(formatJobStart("not-a-time")).toBe("not-a-time");
  });
});
