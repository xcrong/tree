import type { StreamEvent } from "../types";
import { asRecord, asString } from "../utils/asRecord";
import { toStreamEvent } from "./dto";

// SSE 订阅。返回取消函数。
// since：建连游标（<epoch>-<seq>，来自快照响应头 X-Event-Cursor）。服务端从该游标之后补发；
//   之后的断线重连不需前端插手——每条事件带 `id: <epoch>-<seq>` 行，浏览器自动回带
//   Last-Event-ID，续传由协议本身负责（旧的重连回调启发式已不需要）。
// onResync：收到具名帧 `event: resync`（data: {cursor, reason}），表示游标不可续传
//  （后端重启/落后于回放窗口），调用方重拉当前可见快照即可。具名帧不进 onmessage，
//   必须在同一个 EventSource 上另挂 listener。
export interface ResyncFrame {
  // 服务端当前游标（<epoch>-<seq>）：本地基线据此对齐。
  cursor: string;
  reason: string;
}

export interface EventStreamOptions {
  since?: string;
  onEvent: (ev: StreamEvent) => void;
  onResync?: (frame: ResyncFrame) => void;
  onError?: (err: unknown) => void;
}

export function subscribeEvents({ since, onEvent, onResync, onError }: EventStreamOptions): () => void {
  const url = since ? `/api/events?since=${encodeURIComponent(since)}` : "/api/events";
  const src = new EventSource(url);
  src.onmessage = (msg) => {
    try {
      onEvent(toStreamEvent(JSON.parse(msg.data)));
    } catch (err) {
      onError?.(err);
    }
  };
  // resync 是具名事件（event: resync），不会进 onmessage，必须单独监听。
  // 载荷解析失败也当不可续传处理（reason=unknown）：宁可多拉一次快照。
  src.addEventListener("resync", (ev) => {
    const raw = (ev as MessageEvent).data as unknown;
    try {
      const o = asRecord(typeof raw === "string" ? JSON.parse(raw) : raw);
      onResync?.({ cursor: asString(o.cursor), reason: asString(o.reason) || "unknown" });
    } catch (err) {
      onError?.(err);
      onResync?.({ cursor: "", reason: "unknown" });
    }
  });
  src.onerror = (err) => onError?.(err);
  return () => src.close();
}