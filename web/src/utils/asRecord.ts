// fetch/SSE 边界未类型化 JSON 的唯一收窄入口：字段读取靠 typeof 窄化，禁止 any 透传到展示层类型。
export type RawRecord = Record<string, unknown>;

export function asRecord(raw: unknown): RawRecord {
  return typeof raw === "object" && raw !== null ? (raw as RawRecord) : {};
}

export function asString(v: unknown): string {
  return typeof v === "string" ? v : "";
}
