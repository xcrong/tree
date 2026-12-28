import { useEffect, useRef, useState, type MouseEvent } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { log } from "../log";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { initialFitSize, sameTermSize, shouldDeferLocalFit } from "../utils/terminalFit";
import { t, useT } from "../i18n";
import shellStyles from "./shell.module.css";

// 终端屏幕提示走全局 t（effect 回调内读当前 locale，不依赖组件重渲触发重连）。
function exitedNotice(code: number): string {
  return `\r\n[${t("已退出，code {code}", { code })}]`;
}

function disconnectNotice(): string {
  return "\r\n[" + t("连接中断，点「重连」重试") + "]";
}

// Cmd（mac）/ Ctrl（win/linux）+ 点击才跳转：裸点击保留给选中文本，防误触（对齐 VSCode/iTerm）。
// 只放行 http(s)，防 javascript: 等伪协议 XSS。
function openExternalLink(uri: string): void {
  let url: URL;
  try {
    url = new URL(uri);
  } catch {
    return;
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return;
  const win = window.open();
  if (win) {
    try {
      win.opener = null;
    } catch {
      // Electron 下置空 opener 可能抛，忽略即可。
    }
    win.location.href = url.href;
  } else {
    log.warn("terminal.link_blocked", "浏览器拦截了链接弹窗 uri=" + url.href);
  }
}

function handleLinkClick(e: globalThis.MouseEvent, uri: string): void {
  if (!e.metaKey && !e.ctrlKey) return;
  e.preventDefault();
  openExternalLink(uri);
}

// 终端 Tab：xterm.js 只负责渲染与按键，真正的 shell 由后端 PTY 按实例键常驻（主区 tab 与右侧窗格各一份，互不相干）。
// 一条 WS 只是该实例的一个 attach；断线重连靠服务端 snapshot 恢复屏幕，进程不被杀。
// 上行统一文本 JSON（write/resize 带 sequence），下行文本控制帧 + 二进制原文：
// 实时输出帧前有 output 头，snapshot 后的裸二进制是回放（不计输出序号）。

const cssVar = (name: string): string =>
  getComputedStyle(document.documentElement).getPropertyValue(name).trim();

function wsUrl(threadId: string, instanceId: string, fit?: { cols: number; rows: number } | null): string {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  const base = `${proto}//${window.location.host}/api/threads/${encodeURIComponent(threadId)}/terminal`;
  // 握手尺寸取最近一次成功 fit（fitAndResize 成功路径记 fittedSize）：无记录时整对省略，
  // 有记录时成对追加 cols/rows，不占上行 sequence。slot 必填实例键，缺省连错实例的历史语义已删。
  const params = new URLSearchParams();
  params.set("slot", instanceId);
  if (fit) {
    params.set("cols", String(fit.cols));
    params.set("rows", String(fit.rows));
  }
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

// 意外断开的退避序列（ms）：到顶后转手动重连，避免无限重试刷屏/打死服务端。
const RECONNECT_DELAYS = [400, 800, 1600, 3200, 6400, 10000];

type ConnState = "connecting" | "online" | "reconnecting" | "offline";

type PendingFrame = {
  wire: string; // 预序列化好的文本 JSON
  sequence: number;
  bytes: number; // 计入输入窗口的字节数；resize 为 0
};

const SETTLE_MS = 220; // 尺寸结算窗：面板动画停稳后才上报最后一帧 resize

const FALLBACK_WINDOW = 64 * 1024; // ready 到达前的窗口兜底
const MAX_WRITE_BYTES = 16 * 1024; // 与后端 terminalMaxWriteBytes 一致
const encoder = new TextEncoder();
const utf8Len = (s: string): number => encoder.encode(s).length;

// 按 Unicode 码点切分，保证每片都是合法字符串且 UTF-8 字节数不超上限（避免整帧被 too-large 拒收）。
function splitInput(s: string): string[] {
  if (utf8Len(s) <= MAX_WRITE_BYTES) return [s];
  const out: string[] = [];
  let cur = "";
  let bytes = 0;
  for (const ch of s) {
    const n = utf8Len(ch);
    if (bytes + n > MAX_WRITE_BYTES && cur) {
      out.push(cur);
      cur = "";
      bytes = 0;
    }
    cur += ch;
    bytes += n;
  }
  if (cur) out.push(cur);
  return out;
}

export default function TerminalView({
  threadId,
  active,
  instanceId,
  autoFocus = true,
  onExited,
  onInsertToThread,
  onSendToThread,
}: {
  threadId: string;
  active: boolean;
  // 实例身份（命名空间键）：主区 tab 为 tab:terminal:N、右侧窗格为 right:main|2|3，决定连哪个常驻 shell，不同实例互不相干。
  instanceId: string;
  // autoFocus=false：与编辑器同屏时（右侧面板）连接/切 Thread 只量尺寸不抢焦点（焦点归编辑器）。
  autoFocus?: boolean;
  // 正常退出（无 error 的 exit 帧，如手输 exit）回调：右侧面板据此自动关闭；异常退出不回调，报错留在面板里看。
  onExited?: () => void;
  // 右键菜单：把选中文本插进该 Thread 的编辑器草稿 / 直接提交一条 Thread 消息。
  // xterm 只管渲染，文本经回调出终端组件（不感知草稿与发送通道）。
  onInsertToThread?: (text: string) => void;
  onSendToThread?: (text: string) => void;
}) {
  const t = useT();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const retryRef = useRef<() => void>(() => {});
  // 主 effect 的 fitAndResize 出口：切回 Tab 时走同一回放闸/结算闸，不另开直报 resize 的后门。
  const requestFitRef = useRef<() => void>(() => {});
  // 后端写权镜像（state 帧）：非属主端首次输入先 claim 夺权；只更新 ref，不渲染只读提示。
  const writableRef = useRef(true);
  // 重开终端连接：+1 触发 effect 重建（旧连接 detach、旧 xterm 由 cleanup 收尾），后端新建 shell。
  const [reopenSeq, setReopenSeq] = useState(0);
  const [exited, setExited] = useState<{ code: number; error: string } | null>(null);
  const [connState, setConnState] = useState<ConnState>("connecting");
  // 右键菜单快照：坐标已夹到视口内，text 是右击那刻的选中（菜单点按后选区可能已变）。
  const [menu, setMenu] = useState<{ x: number; y: number; text: string } | null>(null);

  // 退出回调走 ref：调用方传的内联关闭函数每 render 都变，进主 effect 依赖会反复重建连接。
  const onExitedRef = useRef(onExited);
  useEffect(() => {
    onExitedRef.current = onExited;
  }, [onExited]);

  const closeMenu = () => setMenu(null);
  const handleContextMenu = (e: MouseEvent) => {
    e.preventDefault();
    const text = termRef.current?.getSelection() ?? "";
    setMenu({
      x: Math.min(e.clientX, window.innerWidth - 196),
      y: Math.min(e.clientY, window.innerHeight - 156),
      text,
    });
  };
  // 右键菜单开着时 Esc 收起（IME 组字豁免走 useEscapeKey）。
  useEscapeKey(menu !== null, () => setMenu(null));

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    setExited(null);

    const term = new Terminal({
      cursorBlink: true,
      fontFamily: cssVar("--tree-font-mono"),
      fontSize: parseInt(cssVar("--tree-font-xs"), 10) || 12,
      lineHeight: 1.2,
      scrollback: 5000,
      // OSC 8 超链接（程序下发的富链接）：同样要求 Cmd/Ctrl+ 点击，不设就会弹 confirm 确认框。
      linkHandler: { activate: handleLinkClick },
      theme: {
        background: cssVar("--tree-term-bg"),
        foreground: cssVar("--tree-term-fg"),
        cursor: cssVar("--tree-term-fg"),
        selectionBackground: cssVar("--tree-selection-bg"),
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    // 纯文本 URL 识别（裸 http(s) 链接）：无此 addon 时链接只是普通文本，点什么都没用。
    term.loadAddon(new WebLinksAddon(handleLinkClick));
    term.open(host);
    termRef.current = term;

    let disposed = false;
    let exitedReceived = false;
    let attempt = 0;
    let reconnectTimer: number | null = null;

    // 输入窗口：每个 attach 的 sequence 从 1 递增，未确认字节数超窗口就停发，ack 到了再 flush。
    let nextSeq = 1;
    let inputWindow = FALLBACK_WINDOW;
    let unacked = 0;
    const unackedBySeq = new Map<number, number>();
    const pending: PendingFrame[] = [];
    let expectedOutputSeq = 1; // 本 attach 期望的下一帧实时输出序号
    let broken = false; // 输出缺口/正常退出：忽略本连接的后续帧
    // 回放闸：snapshot 回放写完前冻结尺寸（不 fit、不上报），防动画期逐帧 resize 冲乱回放。
    let replayGate = true;
    let replayLeft = 0;
    // 结算闸：sentSize 是已上报尺寸、pendingSize 是结算窗内最后一帧候选尺寸。
    let sentSize: { cols: number; rows: number } | null = null;
    let pendingSize: { cols: number; rows: number } | null = null;
    let settleTimer: number | null = null;
    // 最近一次成功 fit 的尺寸：仅供重连握手 URL 携带，跨 attach 保留（不随 resetInputState 清）。
    let fittedSize: { cols: number; rows: number } | null = null;

    const flushInput = () => {
      const ws = wsRef.current;
      if (!ws || ws.readyState !== WebSocket.OPEN || broken) return;
      while (pending.length > 0) {
        const frame = pending[0];
        if (frame.bytes > 0 && unacked + frame.bytes > inputWindow) break;
        pending.shift();
        if (frame.bytes > 0) {
          unacked += frame.bytes;
          unackedBySeq.set(frame.sequence, frame.bytes);
        }
        ws.send(frame.wire);
      }
    };

    // 非属主时先夺权再排队：claim 直接走当前 WS、不占 sequence/输入窗口，
    // 同一 WS 顺序保证 claim 先于随后 flush 的 write/resize 到达后端（乐观置位，state 帧随后确认）。
    const claimIfNeeded = () => {
      const ws = wsRef.current;
      if (!writableRef.current && ws?.readyState === WebSocket.OPEN && !broken) {
        ws.send(JSON.stringify({ type: "claim" }));
        writableRef.current = true;
      }
    };

    const queueWrite = (data: string) => {
      claimIfNeeded();
      for (const chunk of splitInput(data)) {
        const bytes = utf8Len(chunk);
        if (bytes === 0) continue;
        const sequence = nextSeq++;
        pending.push({
          wire: JSON.stringify({ type: "write", sequence, data: chunk }),
          sequence,
          bytes,
        });
      }
      flushInput();
    };

    const queueResize = (cols: number, rows: number) => {
      claimIfNeeded();
      const sequence = nextSeq++;
      pending.push({
        wire: JSON.stringify({ type: "resize", sequence, cols, rows }),
        sequence,
        bytes: 0,
      });
      flushInput();
    };

    // 每条新连接都从干净的序号/窗口状态开始；旧连接未确认的输入随旧 attach 一起丢弃。
    const resetInputState = () => {
      // 新 attach 注册即成为写权属主（服务端随即发 state 确认）：先回乐观属主态，免得沿用上一连接的 false 误发 claim。
      writableRef.current = true;
      nextSeq = 1;
      inputWindow = FALLBACK_WINDOW;
      unacked = 0;
      unackedBySeq.clear();
      pending.length = 0;
      expectedOutputSeq = 1;
      broken = false;
      // 闸状态随每次 connect 重置（退避/缺口/手动重连都必经此函数）：先冻结、清结算候选与定时器。
      replayGate = true;
      replayLeft = 0;
      sentSize = null;
      pendingSize = null;
      if (settleTimer !== null) {
        window.clearTimeout(settleTimer);
        settleTimer = null;
      }
    };

    // 结算闸到期：守卫（未 dispose/未 broken/未退出/容器可见/WS OPEN）全过才恰报一次；任一不过弃候选。
    // 推迟的本地缩容在此刻执行并与后端 resize 成对到达：那次 SIGWINCH 重绘会修复缩容可能截断的光标行。
    const flushPendingResize = () => {
      const pending = pendingSize;
      const ws = wsRef.current;
      if (
        disposed ||
        broken ||
        exitedReceived ||
        !pending ||
        host.clientWidth <= 0 ||
        !ws ||
        ws.readyState !== WebSocket.OPEN
      ) {
        pendingSize = null;
        return;
      }
      pendingSize = null;
      try {
        fit.fit();
      } catch (e) {
        log.debug("terminal.fit_failed", "终端尺寸适配失败（容器隐藏时为预期） thread=" + threadId, e);
        return;
      }
      fittedSize = { cols: term.cols, rows: term.rows };
      if (sameTermSize(sentSize, term)) return;
      sentSize = { cols: term.cols, rows: term.rows };
      queueResize(term.cols, term.rows);
    };

    const scheduleSettleResize = (cols: number, rows: number) => {
      if (sameTermSize(sentSize, { cols, rows })) {
        // 与已报尺寸相同：丢弃候选并收掉计时，避免动画回摆到旧尺寸时把过期候选发出去。
        pendingSize = null;
        if (settleTimer !== null) {
          window.clearTimeout(settleTimer);
          settleTimer = null;
        }
        return;
      }
      pendingSize = { cols, rows };
      if (settleTimer !== null) window.clearTimeout(settleTimer);
      settleTimer = window.setTimeout(() => {
        settleTimer = null;
        flushPendingResize();
      }, SETTLE_MS);
    };

    // 容器尺寸变了就重排并同步 PTY；回放闸开期间本地也不 fit（冻结当前尺寸）；
    // Tab 隐藏时容器为 0，fit 会抛，直接跳过等下次可见。放闸后本地变宽照旧跟随，缩容推迟结算（见下）。
    const fitAndResize = () => {
      if (replayGate) return;
      let dims: { cols: number; rows: number } | undefined;
      try {
        dims = fit.proposeDimensions();
      } catch (e) {
        log.debug("terminal.fit_failed", "终端尺寸适配失败（容器隐藏时为预期） thread=" + threadId, e);
        return;
      }
      if (!dims) return;
      fittedSize = { cols: dims.cols, rows: dims.rows };
      if (shouldDeferLocalFit(term, dims)) {
        // 缩容推迟结算（原因见 utils/terminalFit.ts：本地缩容会截断光标行 cell 且不可恢复）。
        scheduleSettleResize(dims.cols, dims.rows);
        return;
      }
      try {
        fit.fit();
      } catch (e) {
        log.debug("terminal.fit_failed", "终端尺寸适配失败（容器隐藏时为预期） thread=" + threadId, e);
        return;
      }
      fittedSize = { cols: term.cols, rows: term.rows };
      scheduleSettleResize(term.cols, term.rows);
    };
    requestFitRef.current = fitAndResize;

    // 首帧定量：xterm 出生默认 80×24（1080p 下约半屏高），而回放闸放行前的 fit 全被冻结，
    // 于是新建/重建终端先画半屏、放闸那刻才跳全高。这里在首个 connect 前先按容器本地定量
    // （不占上行序号、不上报），随后 fittedSize 进握手 URL：后端 GetOrCreate/Attach 直接按
    // 这个尺寸出生，shell 的初始排版也不会先按 80 列折行再被 SIGWINCH 重画。
    // 缓冲还是空的，所以不得 defer 分支（见 initialFitSize 的退化尺寸条件）。
    const initialFit = () => {
      let dims: { cols: number; rows: number } | undefined;
      try {
        dims = fit.proposeDimensions();
      } catch (e) {
        log.debug("terminal.fit_failed", "终端首帧定量失败 thread=" + threadId, e);
        return;
      }
      if (!initialFitSize(dims)) return;
      try {
        fit.fit();
      } catch (e) {
        log.debug("terminal.fit_failed", "终端首帧定量失败 thread=" + threadId, e);
        return;
      }
      fittedSize = { cols: term.cols, rows: term.rows };
    };

    const connect = () => {
      if (disposed || exitedReceived) return;
      resetInputState();
      const ws = new WebSocket(wsUrl(threadId, instanceId, fittedSize));
      ws.binaryType = "arraybuffer";
      wsRef.current = ws;
      setConnState((s) => (attempt === 0 ? "connecting" : s));

      ws.onopen = () => {
        if (disposed || wsRef.current !== ws) return;
        attempt = 0;
        setConnState("online");
        fitAndResize();
        if (autoFocus) term.focus();
      };
      ws.onmessage = (ev: MessageEvent) => {
        if (disposed || wsRef.current !== ws || broken) return;
        if (typeof ev.data === "string") {
          let msg: {
            type?: string;
            code?: number;
            error?: string;
            writable?: boolean;
            sequence?: number;
            inputWindow?: number;
            bytes?: number;
          };
          try {
            msg = JSON.parse(ev.data) as typeof msg;
          } catch (e) {
            log.warn("terminal.bad_control_frame", "终端控制帧解析失败 thread=" + threadId, e);
            return;
          }
          switch (msg.type) {
            case "ready":
              if (typeof msg.inputWindow === "number" && msg.inputWindow > 0) {
                inputWindow = msg.inputWindow;
              }
              flushInput();
              break;
            case "snapshot":
              // snapshot 文本帧后紧跟一帧二进制回放：先清空旧屏幕，回放落到干净缓冲区。
              // 登记回放字节数：无回放立即放闸 fit；有回放等回放帧写完（见二进制分支）才放闸。
              term.reset();
              replayLeft = msg.bytes ?? 0;
              if (replayLeft <= 0) {
                replayLeft = 0;
                replayGate = false;
                fitAndResize();
              }
              break;
            case "state":
              writableRef.current = msg.writable !== false;
              break;
            case "ack": {
              const freed = unackedBySeq.get(msg.sequence ?? 0);
              if (freed !== undefined) {
                unacked = Math.max(0, unacked - freed);
                unackedBySeq.delete(msg.sequence ?? 0);
              }
              flushInput();
              break;
            }
            case "output":
              if ((msg.sequence ?? -1) !== expectedOutputSeq) {
                // 输出序号缺口：屏幕状态不可信，丢弃当前连接重连取新 snapshot（不增量补帧）。
                broken = true;
                log.warn("terminal.output_seq_gap", "终端输出序号缺口，丢弃连接重连 thread=" + threadId + " expected=" + expectedOutputSeq + " got=" + (msg.sequence ?? -1));
                if (settleTimer !== null) {
                  window.clearTimeout(settleTimer);
                  settleTimer = null;
                }
                pendingSize = null;
                term.reset();
                ws.close();
                return;
              }
              expectedOutputSeq = (msg.sequence ?? 0) + 1;
              break;
            case "exit":
              exitedReceived = true;
              broken = true;
              setExited({ code: msg.code ?? 0, error: msg.error ?? "" });
              if (!msg.error) {
                term.write(exitedNotice(msg.code ?? 0));
                // 正常退出通知宿主（右侧面板自动关闭）；带 error 是启动失败，留面板展示错误与「重开」。
                onExitedRef.current?.();
              }
              setConnState("offline");
              break;
          }
          return;
        }
        // 二进制：snapshot 回放或实时输出原文，两者都直接写屏幕。
        // 回放帧（闸开且 replayLeft 未归零）在 write 回调里放闸：回调=该帧解析完成，
        // 放闸后 fitAndResize 一次（本地跟随 + 经结算闸上报），回调内复查连接状态防迟到放闸。
        const bytes = new Uint8Array(ev.data as ArrayBuffer);
        if (replayGate && replayLeft > 0) {
          replayLeft -= bytes.byteLength;
          if (replayLeft <= 0) {
            replayLeft = 0;
            term.write(bytes, () => {
              if (disposed || broken || exitedReceived) return;
              replayGate = false;
              fitAndResize();
            });
          } else {
            term.write(bytes);
          }
        } else {
          term.write(bytes);
        }
      };
      ws.onerror = () => {
        // 具体原因在 onclose 里统一处理（重连/停手），这里不重复写屏；仅 debug 留痕。
        log.debug("terminal.ws_error", `终端 WS 出错 thread=${threadId}`);
      };
      ws.onclose = (ev) => {
        if (disposed || wsRef.current !== ws) return;
        wsRef.current = null;
        if (exitedReceived) return; // 正常退出不重连，保留历史与「重开」。
        log.warn("terminal.ws_closed", "终端 WS 关闭 thread=" + threadId + " code=" + ev.code + " reason=" + (ev.reason || "") + " attempt=" + attempt);
        if (attempt >= RECONNECT_DELAYS.length) {
          setConnState("offline");
          term.write(disconnectNotice());
          return;
        }
        const delay = RECONNECT_DELAYS[attempt++];
        setConnState("reconnecting");
        reconnectTimer = window.setTimeout(() => {
          reconnectTimer = null;
          connect();
        }, delay);
      };
    };

    retryRef.current = () => {
      if (disposed || exitedReceived) return;
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      attempt = 0;
      connect();
    };

    const dataDisp = term.onData(queueWrite);
    const binaryDisp = term.onBinary(queueWrite);

    let raf = 0;
    const observer = new ResizeObserver(() => {
      if (raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        fitAndResize();
      });
    });
    observer.observe(host);
    initialFit();
    fitAndResize();
    connect();

    return () => {
      disposed = true;
      retryRef.current = () => {};
      requestFitRef.current = () => {};
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
      if (settleTimer !== null) window.clearTimeout(settleTimer);
      observer.disconnect();
      if (raf) cancelAnimationFrame(raf);
      dataDisp.dispose();
      binaryDisp.dispose();
      const ws = wsRef.current;
      if (ws) {
        ws.onopen = null;
        ws.onmessage = null;
        ws.onerror = null;
        ws.onclose = null;
        ws.close();
      }
      wsRef.current = null;
      term.dispose();
      termRef.current = null;
    };
  }, [threadId, instanceId, reopenSeq, autoFocus]);

  // 从别的 Tab 切回：经主 effect 的 fitAndResize 重新量尺寸（走同一回放闸/结算闸）、把焦点交还终端。
  useEffect(() => {
    if (!active) return;
    const term = termRef.current;
    if (!term) return;
    // 先同步量一次：Tab 从隐藏切回时容器已经可见、尺寸立即可量，别把 80×24 的旧排版多画一帧（挂载时隐藏起来的 Tab 必踩）。
    requestFitRef.current();
    const raf = requestAnimationFrame(() => {
      requestFitRef.current();
      if (autoFocus) term.focus();
    });
    return () => cancelAnimationFrame(raf);
  }, [active, autoFocus]);

  const showStatus = !exited && (connState === "reconnecting" || connState === "offline");
  const statusText =
    connState === "reconnecting" ? t("连接断开，重连中…") : t("连接中断（服务端可能已重启，重连将恢复为新连接）");

  const hasSelection = (menu?.text.trim() ?? "") !== "";
  const menuAction = (fn?: (text: string) => void) => () => {
    if (menu && fn) fn(menu.text);
    setMenu(null);
  };

  return (
    <div className={shellStyles.terminalPane} onContextMenu={handleContextMenu}>
      <div ref={hostRef} className={shellStyles.terminalHost} />
      {menu && (
        <>
          <div
            className={shellStyles.termMenuBackdrop}
            onClick={closeMenu}
            onContextMenu={(e) => {
              e.preventDefault();
              closeMenu();
            }}
          />
          <div className={shellStyles.termContextMenu} style={{ left: menu.x, top: menu.y }} role="menu">
            <button
              type="button"
              role="menuitem"
              disabled={!hasSelection}
              onClick={() => {
                const text = menu.text;
                if (navigator.clipboard) {
                  void navigator.clipboard.writeText(text).catch((e: unknown) => {
                    log.warn("terminal.copy_failed", "复制终端选中文本失败 thread=" + threadId, e);
                  });
                }
                closeMenu();
              }}
            >
              {t("复制选中文本")}
            </button>
            <button
              type="button"
              role="menuitem"
              disabled={!hasSelection || !onInsertToThread}
              onClick={menuAction(onInsertToThread)}
            >
              {t("插入到 Thread 编辑器")}
            </button>
            <button
              type="button"
              role="menuitem"
              disabled={!hasSelection || !onSendToThread}
              onClick={menuAction(onSendToThread)}
            >
              {t("发送到 Thread")}
            </button>
            {!hasSelection && <div className={shellStyles.termContextMenuHint}>{t("先在终端里选中文本，再右键发送")}</div>}
          </div>
        </>
      )}
      {showStatus && (
        <div className={shellStyles.terminalFoot}>
          <span>{statusText}</span>
          {connState === "offline" && (
            <button className={shellStyles.link} onClick={() => retryRef.current()}>
              {t("重连")}
            </button>
          )}
        </div>
      )}
      {exited && (
        <div className={shellStyles.terminalFoot}>
          <span>{exited.error !== "" ? exited.error : t("进程已退出（code {code}）", { code: exited.code })}</span>
          <button className={shellStyles.link} onClick={() => setReopenSeq((s) => s + 1)}>
            {t("重开")}
          </button>
        </div>
      )}
    </div>
  );
}
