// HTTP 传输层：BASE 拼接、JSON 收发、错误体归一（后端非 2xx 一律 {error} 中文）。
// 单独成文件是为了让 api/client（业务接口）与 api/gitView 共用同一实现且互不循环依赖。
import { log } from "../log";

// 同源为空串（后端与前端同站）；上传/附件直链复用同一前缀。
export const BASE = "";

// 后端错误体一律 {error} 中文；网络层异常走 fetch 原错。
function toErrorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err ?? "请求失败");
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
  return reqInner<T>(path, init, undefined);
}

// 带超时的请求（在线更新下载替换耗时，fetch 超时 5 分钟；超时抛中文错）。
export async function reqTimeout<T>(path: string, init: RequestInit | undefined, ms: number): Promise<T> {
  const ctl = new AbortController();
  const timer = window.setTimeout(() => ctl.abort(), ms);
  try {
    return await reqInner<T>(path, init, ctl.signal);
  } catch (e) {
    if (ctl.signal.aborted) { log.warn("api.timeout", (init?.method ?? "GET") + " " + path + " 请求超时", e); throw new Error(`${init?.method ?? "GET"} ${path} 请求超时`); }
    throw e;
  } finally {
    window.clearTimeout(timer);
  }
}

async function reqInner<T>(path: string, init: RequestInit | undefined, signal: AbortSignal | undefined): Promise<T> {
  let res: Response;
  try {
    res = await fetch(`${BASE}${path}`, {
      headers: { "Content-Type": "application/json" },
      ...init,
      ...(signal ? { signal } : {}),
    });
  } catch (e) {
    // 取消是调用方的正常流程（@ 补全连打取消上一个请求 / reqTimeout 超时自取消）：
    // 不是后端不可达，不记 error 日志，但仍抛错让调用方按 signal.aborted 判型丢弃。
    if (signal?.aborted === true || init?.signal?.aborted === true) {
      throw new Error(`请求已取消：${path}`);
    }
    log.error("api.unreachable", `${init?.method ?? "GET"} ${path} 后端不可达`, e);
    throw new Error(`后端不可达：${toErrorMessage(e)}`);
  }
  if (!res.ok) {
    let msg = `${init?.method ?? "GET"} ${path} -> ${res.status}`;
    try {
      const body: unknown = await res.clone().json();
      if (typeof body === "object" && body !== null) {
        const errText = (body as Record<string, unknown>)["error"];
        if (typeof errText === "string" && errText.trim() !== "") msg = errText;
      }
    } catch (e) {
      log.debug("api.error_body_parse_failed", "错误体非 JSON，回退状态码原文 path=" + path, e);
      // 非 JSON 错误体：回退状态码原文
      try {
        const text = await res.text();
        if (text.trim() !== "") msg = text.trim().slice(0, 300);
      } catch (e) {
        log.debug("api.error_body_read_failed", "错误体读取失败 path=" + path, e);
        // 忽略
      }
    }
    log.warn("api.http_error", `${init?.method ?? "GET"} ${path} -> ${res.status}: ${msg}`);
    throw new ApiError(msg, res.status);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export { toErrorMessage };
