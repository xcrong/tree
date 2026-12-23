// 前端日志：console 镜像 + 转发后端 POST /api/client-log（落 ~/.local/share/tree/log/current.log，
// event=frontend.<name> 可 grep）。阈值读 localStorage tree.logLevel（debug|info|warn|error），
// 缺省 dev=debug、prod=info；转发只发 warn/error（info/debug 仅当阈值=debug 时发，便于本地深挖）。
// 同键（event+message）30s 内去重，防 SSE 断线/5s 轮询失败刷屏。禁止把密钥、prompt 全量塞进
// message/detail：只传路径、状态码、id、长度与截断错误摘要。
export type LogLevel = "debug" | "info" | "warn" | "error";

const ORDER: Record<LogLevel, number> = { debug: 0, info: 1, warn: 2, error: 3 };
const LEVEL_KEY = "tree.logLevel";
const DEDUPE_MS = 30_000;
// 去重键含 message（thread id/路径/错误摘要），长运行或不稳定 SSE 下会不断产生新键：
// 超过上限时按插入序淘汰最老的一半，避免 seen 单调增长。
const DEDUPE_MAX_KEYS = 500;
const seen = new Map<string, number>();
let storageUnavailableLogged = false;
let forwardFailedLogged = false;

function threshold(): LogLevel {
  try {
    const v = localStorage.getItem(LEVEL_KEY);
    if (v === "debug" || v === "info" || v === "warn" || v === "error") return v;
  } catch (e) {
    if (!storageUnavailableLogged) {
      storageUnavailableLogged = true;
      console.debug("[log] localStorage 不可用（隐私模式等），走缺省阈值", e);
    }
  }
  return import.meta.env.DEV ? "debug" : "info";
}

function detailOf(err: unknown): string {
  if (err == null) return "";
  if (err instanceof Error) return `${err.name}: ${err.message}`.slice(0, 1000);
  return String(err).slice(0, 1000);
}

function report(level: LogLevel, event: string, message: string, err?: unknown): void {
  const key = `${event}|${message}`;
  const now = Date.now();
  const last = seen.get(key);
  if (last != null && now - last < DEDUPE_MS) return;
  if (seen.size >= DEDUPE_MAX_KEYS) {
    for (const [k, at] of seen) {
      if (now - at >= DEDUPE_MS) seen.delete(k);
    }
    if (seen.size >= DEDUPE_MAX_KEYS) {
      let drop = Math.floor(seen.size / 2);
      for (const k of seen.keys()) {
        if (drop-- <= 0) break;
        seen.delete(k);
      }
    }
  }
  seen.set(key, now);
  try {
    void fetch("/api/client-log", {
      method: "POST",
      keepalive: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        level,
        event,
        message: message.slice(0, 500),
        detail: detailOf(err),
        path: window.location.pathname,
      }),
    }).catch((e) => {
      if (!forwardFailedLogged) {
        forwardFailedLogged = true;
        console.warn("[log] 转发后端失败，后续同类失败不再重复提示", e);
      }
      // 日志通道自身失败不递归、不打扰用户：后端不可达时这条本就无处可去
    });
  } catch (e) {
    if (!forwardFailedLogged) {
      forwardFailedLogged = true;
      console.warn("[log] 转发后端失败，后续同类失败不再重复提示", e);
    }
    // 同上
  }
}

function emit(level: LogLevel, event: string, message: string, err?: unknown): void {
  if (ORDER[level] < ORDER[threshold()]) return;
  const tag = `[${event}] ${message}`;
  if (level === "error") console.error(tag, err ?? "");
  else if (level === "warn") console.warn(tag, err ?? "");
  else if (level === "debug") console.debug(tag, err ?? "");
  else console.info(tag, err ?? "");
  const forward =
    level === "warn" || level === "error" || threshold() === "debug";
  if (forward) report(level, event, message, err);
}

export const log = {
  debug: (event: string, message: string, err?: unknown) => emit("debug", event, message, err),
  info: (event: string, message: string, err?: unknown) => emit("info", event, message, err),
  warn: (event: string, message: string, err?: unknown) => emit("warn", event, message, err),
  error: (event: string, message: string, err?: unknown) => emit("error", event, message, err),
};

let installed = false;

// 全局兜底：未捕获异常 / 未处理 Promise 拒绝进日志（React 渲染期异常由 ErrorBoundary 另行捕获）。
export function installGlobalLogHandlers(): void {
  if (installed || typeof window === "undefined") return;
  installed = true;
  window.addEventListener("error", (e) => {
    log.error("window_error", e.message || "uncaught error", e.error ?? undefined);
  });
  window.addEventListener("unhandledrejection", (e) => {
    log.error("unhandled_rejection", "unhandled promise rejection", e.reason);
  });
}
