import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { BtwRecord, StreamEvent } from "../types";
import { askBtw, cancelBtw, listBtw, toBtwDelta, toBtwRecord, toErrorMessage } from "../api/client";
import { log } from "../log";
import { t } from "../i18n";
import { showToast } from "../utils/toast";

// /btw 侧问状态：后端 sidecar 是唯一真相，本地只缓存 GET 响应与 SSE 增量（thread.btw_delta /
// thread.btw_record），绝不写 localStorage。切 Thread 按 tid 派生失效（不在 effect 里清 state，
// 符合 react/set-state-in-effect 口径）。
type Snap = { tid: string; records: BtwRecord[] };
const EMPTY_RECORDS: BtwRecord[] = [];
const EMPTY: Snap = { tid: "", records: EMPTY_RECORDS };

type UiState = { tid: string; open: boolean; activeId: string | null; busy: boolean };
const EMPTY_UI: UiState = { tid: "", open: false, activeId: null, busy: false };

// 瞬态展示态（只活在前端，不进 sidecar）：reasoning=思考增量（重新拼接），ticker=工具行走马灯。
// key = `${recordId}:${turnIndex}`；终态 btw_record 到达时按 recordId 前缀清掉。
export interface BtwTransient {
  reasoning: string;
  ticker: string;
}
const EMPTY_TRANSIENT: BtwTransient = { reasoning: "", ticker: "" };

// 归属不匹配（切 Thread 后 UI 尚未在旧 tid 上落过写）时当空状态起底，所有写都按当前 tid 重起。
function snapFor(prev: Snap, tid: string): Snap {
  return prev.tid === tid ? prev : { tid, records: EMPTY_RECORDS };
}

export function useBtw(selectedThreadId: string) {
  const [snap, setSnap] = useState<Snap>(EMPTY);
  const [ui, setUi] = useState<UiState>(EMPTY_UI);
  const [transient, setTransient] = useState<Record<string, BtwTransient>>({});
  const records = snap.tid === selectedThreadId ? snap.records : EMPTY_RECORDS;
  const open = ui.tid === selectedThreadId && ui.open;
  const activeId = ui.tid === selectedThreadId ? ui.activeId : null;
  const busy = ui.tid === selectedThreadId && ui.busy;
  const tidRef = useRef(selectedThreadId);
  const genRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  // GET 在途期间落地的本地写/SSE 增量：GET 回的是请求时刻的快照，直接覆盖会抹掉先到的更新，
  // 每次 refresh 建一份 ops，快照回来后再重放合并。
  const opsRef = useRef<Map<string, BtwRecord> | null>(null);

  useEffect(() => {
    tidRef.current = selectedThreadId;
  }, [selectedThreadId]);

  const patchUi = useCallback((patch: Partial<Omit<UiState, "tid">>) => {
    setUi((prev) => {
      const base = prev.tid === tidRef.current ? prev : { ...EMPTY_UI, tid: tidRef.current };
      return { ...base, ...patch };
    });
  }, []);

  const refresh = useCallback(() => {
    const gen = ++genRef.current;
    abortRef.current?.abort();
    const tid = tidRef.current;
    if (!tid) return;
    const ctl = new AbortController();
    abortRef.current = ctl;
    const ops = new Map<string, BtwRecord>();
    opsRef.current = ops;
    listBtw(tid, ctl.signal)
      .then((list) => {
        if (opsRef.current === ops) opsRef.current = null;
        if (gen !== genRef.current || ctl.signal.aborted || tidRef.current !== tid) return;
        const merged = new Map(list.map((r) => [r.id, r] as const));
        for (const [id, rec] of ops) merged.set(id, rec);
        setSnap({ tid, records: Array.from(merged.values()) });
      })
      .catch((err) => {
        if (opsRef.current === ops) opsRef.current = null;
        if (gen !== genRef.current || ctl.signal.aborted) return;
        log.warn("btw.list_failed", `侧问历史拉取失败 thread=${tid}`, err);
        showToast(t("侧问历史拉取失败：{msg}", { msg: toErrorMessage(err) }), "error");
      });
  }, []);

  useEffect(() => {
    refresh();
    return () => {
      abortRef.current?.abort();
    };
  }, [selectedThreadId, refresh]);

  const upsert = useCallback((rec: BtwRecord) => {
    opsRef.current?.set(rec.id, rec);
    setSnap((prev) => {
      const base = snapFor(prev, tidRef.current);
      const idx = base.records.findIndex((x) => x.id === rec.id);
      if (idx < 0) return { ...base, records: [...base.records, rec] };
      const next = base.records.slice();
      next[idx] = rec;
      return { ...base, records: next };
    });
  }, []);

  // SSE 事件按 recordId 落地：btw_record 整条替换，btw_delta 把增量追加到对应轮次。
  // 只认当前 threadId；与 POST 回包并进本地天然幂等。
  const applyEvent = useCallback(
    (ev: StreamEvent) => {
      if (!ev.threadId || ev.threadId !== tidRef.current) return;
      if (ev.type === "thread.btw_record") {
        const payload = ev.payload as Record<string, unknown> | null;
        const rec = payload && typeof payload === "object" ? toBtwRecord(payload.record) : null;
        if (rec && rec.threadId === ev.threadId) {
          upsert(rec);
          // 终态：该 topic 的瞬态展示态（思考/工具行）退场，历史只留可见正文。
          const prefix = `${rec.id}:`;
          setTransient((prev) => {
            const keys = Object.keys(prev).filter((k) => k.startsWith(prefix));
            if (keys.length === 0) return prev;
            const next = { ...prev };
            for (const k of keys) delete next[k];
            return next;
          });
        }
        return;
      }
      if (ev.type === "thread.btw_delta") {
        const delta = toBtwDelta(ev.payload);
        if (!delta) return;
        // 思考/工具行走瞬态展示面：不写 answer、不进 sidecar（终态记录里看不到它们）。
        if (delta.kind === "reasoning" || delta.kind === "tool") {
          const key = `${delta.recordId}:${delta.turnIndex}`;
          setTransient((prev) => {
            const cur = prev[key] ?? EMPTY_TRANSIENT;
            const next = delta.kind === "reasoning"
              ? { ...cur, reasoning: cur.reasoning + delta.text }
              : { ...cur, ticker: delta.text };
            return { ...prev, [key]: next };
          });
          return;
        }
        setSnap((prev) => {
          const base = snapFor(prev, tidRef.current);
          const idx = base.records.findIndex((x) => x.id === delta.recordId);
          if (idx < 0) return base;
          const rec = base.records[idx];
          if (delta.turnIndex >= rec.turns.length) return base;
          const turns = rec.turns.slice();
          const turn = turns[delta.turnIndex];
          turns[delta.turnIndex] = { ...turn, answer: turn.answer + delta.text, status: "running" };
          const next = { ...rec, turns };
          opsRef.current?.set(rec.id, next);
          const list = base.records.slice();
          list[idx] = next;
          return { ...base, records: list };
        });
      }
    },
    [upsert],
  );

  const ask = useCallback(
    async (question: string, recordId?: string): Promise<boolean> => {
      const tid = tidRef.current;
      const q = question.trim();
      if (!tid || q === "") return false;
      patchUi({ busy: true });
      try {
        const rec = await askBtw(tid, q, recordId);
        if (tidRef.current === tid) {
          upsert(rec);
          patchUi({ open: true, activeId: rec.id });
        }
        return true;
      } catch (err) {
        log.warn("btw.ask_failed", `旁路提问失败 thread=${tid}`, err);
        showToast(t("旁路提问失败：{msg}", { msg: toErrorMessage(err) }), "error");
        return false;
      } finally {
        patchUi({ busy: false });
      }
    },
    [patchUi, upsert],
  );

  const cancel = useCallback(async (recordId: string) => {
    const tid = tidRef.current;
    if (!tid || !recordId) return;
    try {
      await cancelBtw(tid, recordId);
    } catch (err) {
      log.warn("btw.cancel_failed", `取消旁路提问失败 thread=${tid}`, err);
      showToast(t("取消旁路提问失败：{msg}", { msg: toErrorMessage(err) }), "error");
    }
  }, []);

  const openHistory = useCallback(() => {
    patchUi({ open: true });
  }, [patchUi]);

  const select = useCallback(
    (id: string) => {
      patchUi({ activeId: id });
    },
    [patchUi],
  );

  // 当前 topic：显式选中优先，缺失/未选回落最新一条（后端升序，最新在末尾）。
  const active = useMemo(() => {
    if (activeId) {
      const hit = records.find((r) => r.id === activeId);
      if (hit) return hit;
    }
    return records.length > 0 ? records[records.length - 1] : null;
  }, [records, activeId]);
  // 收起面板只是隐藏（Esc/×）：在跑的侧问继续跑，可从底栏「旁路提问」入口再打开；
  // 取消是面板内的显式按钮，不把「关窗」等同于「杀任务」。
  const closePanel = useCallback(() => {
    patchUi({ open: false });
  }, [patchUi]);

  // 是否有侧问在跑（底栏入口的小圆点据此亮起，关窗后也能看出还有活在跑）。
  const running = useMemo(
    () => records.some((r) => r.turns.some((turn) => turn.status === "running")),
    [records],
  );

  // 瞬态展示态读取（未命中回稳定空对象，面板侧不需判 undefined）。
  const transientFor = useCallback(
    (recordId: string, turnIndex: number): BtwTransient => transient[`${recordId}:${turnIndex}`] ?? EMPTY_TRANSIENT,
    [transient],
  );

  // 返回值做稳定化：此对象进 App → useThreadMutations / BtwPanel，流式每帧重渲不制造多余变更。
  return useMemo(
    () => ({
      records,
      activeId,
      active,
      open,
      busy,
      running,
      openHistory,
      closePanel,
      select,
      ask,
      cancel,
      applyEvent,
      refresh,
      transientFor,
    }),
    [records, activeId, active, open, busy, running, openHistory, closePanel, select, ask, cancel, applyEvent, refresh, transientFor],
  );
}

export type BtwController = ReturnType<typeof useBtw>;
