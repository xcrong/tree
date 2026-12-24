// HTTP 传输层：BASE 拼接、JSON 收发、错误体归一（后端非 2xx 一律 {error} 中文）。
// 单独成文件是为了让 api/client（业务接口）与 api/gitView 共用同一实现且互不循环依赖。
import { t } from "../i18n";
import { log } from "../log";

// 同源为空串（后端与前端同站）；上传/附件直链复用同一前缀。
export const BASE = "";

// 后端错误体一律 {error} 中文；网络层异常走 fetch 原错。
function toErrorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? t("请求失败"));
}

// HTTP 错误：message 保持后端 {error} 原文（UI 直展），另挂 status 供调用方判型（如 404 删本地）。
export class ApiError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export async function req<T>(path: string, init?: RequestInit): Promise<T> {
  return (await reqWithHeaders<T>(path, init)).data;
}

// 快照回包：数据 + 响应头。快照接口的 X-Event-Cursor 是事件续传起点，必须与快照同一次请求取回
// （后端保证「读状态前先取游标」，分两次请求就会错位）。
interface RequestResult<T> {
  data: T;
  headers: Headers;
}

export function reqWithHeaders<T>(path: string, init?: RequestInit): Promise<RequestResult<T>> {
  return reqInner<T>(path, init, undefined);
}

// 带超时的请求（在线更新下载替换耗时，fetch 超时 5 分钟；超时抛中文错）。
export async function reqTimeout<T>(path: string, init: RequestInit | undefined, ms: number): Promise<T> {
  const ctl = new AbortController();
  const timer = window.setTimeout(() => ctl.abort(), ms);
  try {
    return (await reqInner<T>(path, init, ctl.signal)).data;
  } catch (e) {
    if (ctl.signal.aborted) { log.warn("api.timeout", (init?.method ?? "GET") + " " + path + " 请求超时", e); throw new Error(t("{method} {path} 请求超时", { method: init?.method ?? "GET", path })); }
    throw e;
  } finally {
    window.clearTimeout(timer);
  }
}

// 非 2xx 错误体解析：后端 {error} 中文优先，非 JSON 回退响应文本（截断 300），读取失败用 fallback
// （状态码原文）。reqInner 与 uploadAttachment 共用，错误口径同源。
export async function errorMessageOf(res: Response, fallback: string, label: string): Promise<string> {
  let msg = fallback;
  try {
    const body: unknown = await res.clone().json();
    if (typeof body === "object" && body !== null) {
      const errText = (body as Record<string, unknown>)["error"];
      if (typeof errText === "string" && errText.trim() !== "") msg = errText;
    }
  } catch (e) {
    log.debug("api.error_body_parse_failed", "错误体非 JSON，回退状态码原文 " + label, e);
    try {
      const text = await res.text();
      if (text.trim() !== "") msg = text.trim().slice(0, 300);
    } catch (e2) {
      log.debug("api.error_body_read_failed", "错误体读取失败 " + label, e2);
      // 忽略
    }
  }
  return msg;
}

async function reqInner<T>(path: string, init: RequestInit | undefined, signal: AbortSignal | undefined): Promise<RequestResult<T>> {
  let res: Response;
  // 调用方自带的头（如 Idempotency-Key）与默认 Content-Type 合并：
  // 直接 spread init 会把整个 headers 覆盖掉，丢默认 JSON 头。
  const { headers: initHeaders, ...rest } = init ?? {};
  try {
    res = await fetch(`${BASE}${path}`, {
      ...rest,
      headers: { "Content-Type": "application/json", ...(initHeaders as Record<string, string> | undefined) },
      ...(signal ? { signal } : {}),
    });
  } catch (e) {
    // 取消是调用方的正常流程（@ 补全连打取消上一个请求 / reqTimeout 超时自取消）：
    // 不是后端不可达，不记 error 日志，但仍抛错让调用方按 signal.aborted 判型丢弃。
    if (signal?.aborted === true || init?.signal?.aborted === true) {
      throw new Error(t("请求已取消：{path}", { path }));
    }
    log.error("api.unreachable", `${init?.method ?? "GET"} ${path} 后端不可达`, e);
    throw new Error(t("后端不可达：{detail}", { detail: toErrorMessage(e) }));
  }
  if (!res.ok) {
    const label = `${init?.method ?? "GET"} ${path} -> ${res.status}`;
    const msg = await errorMessageOf(res, label, `path=${path}`);
    log.warn("api.http_error", `${label}: ${msg}`);
    throw new ApiError(msg, res.status);
  }
  if (res.status === 204) return { data: undefined as T, headers: res.headers };
  return { data: (await res.json()) as T, headers: res.headers };
}

export { toErrorMessage };

// 幂等键：同一 key 重复 POST 后端只回放上次响应、不重复执行。
// 默认每次调用新发一个（一次点击 = 一次提交）；调用方自己重试时把同一次的 key 传回来。
// 非安全上下文（http://<LAN-IP>）无 crypto.randomUUID，退回时间+随机数（幂等只需够用的唯一性）。
export function newIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  return `k-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export function writeHeaders(idempotencyKey?: string): Record<string, string> {
  return { "Idempotency-Key": idempotencyKey ?? newIdempotencyKey() };
}
