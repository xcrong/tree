// fetch/SSE 边界未类型化 JSON 的唯一收窄入口：字段读取靠 typeof 窄化，禁止 any 透传到展示层类型。
import { log } from "../log";

export type RawRecord = Record<string, unknown>;

export function asRecord(raw: unknown): RawRecord {
  return typeof raw === "object" && raw !== null ? (raw as RawRecord) : {};
}

export function asString(v: unknown): string {
  return typeof v === "string" ? v : "";
}

// 枚举白名单：后端回脏枚举会静默污染联合类型，故在边界校验。
// 缺失/空静默回退默认；非空非法值去重 warn 一次后回退。
const badEnumWarned = new Set<string>();

export function pickEnum<T extends string>(field: string, v: unknown, allow: readonly T[], fallback: T): T {
  if (typeof v !== "string" || v === "") return fallback;
  if ((allow as readonly string[]).includes(v)) return v as T;
  const key = `${field}:${v}`;
  if (!badEnumWarned.has(key)) {
    badEnumWarned.add(key);
    log.warn("api.enum_fallback", `非法枚举已回退 ${key} -> ${fallback}`);
  }
  return fallback;
}
