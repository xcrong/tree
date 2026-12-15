import type { Message } from "../types";
import type { ToolItem } from "./toolrun";
import { log } from "../log";
import { blockSig, dedupeKey } from "../utils/streamKeys";

// segPlan：ThreadHistory 段内渲染计划纯函数（无 React），折叠组按正文隔断：
// 两段正文之间的思考+工具（跨多条 assistant 消息）合为一组，遇正文/spawn/段尾才 flush；
// 真孤儿结果（全量无 call）自成一组，不再回退裸文本。
// spawn 配对结果 JSON：{subthreadId,title,taskId}，只认新后端键，不做历史兼容。
export function parseSpawnResult(text: string): { subthreadId: string; title: string } {
  try {
    const v: unknown = JSON.parse(text);
    if (typeof v !== "object" || v === null) return { subthreadId: "", title: "" };
    const r = v as Record<string, unknown>;
    const sid = r.subthreadId ?? r.subthreadID ?? r.id ?? "";
    const title = r.title ?? "";
    return { subthreadId: typeof sid === "string" ? sid : String(sid ?? ""), title: typeof title === "string" ? String(title ?? "") : String(title ?? "") };
  } catch (e) {
    log.warn("segplan.spawn_result_parse_failed", "spawn 结果解析失败，按无配对处理", e);
    return { subthreadId: "", title: "" };
  }
}

export type GroupSeqItem =
  | { t: "thought"; text: string; key: string }
  | { t: "tool"; item: ToolItem; key: string };

// 折叠组标题（唯一口径）：纯工具为 “N tools”，混思考为 “N tools, M thoughts”；
// 有失败条时末尾追加 “N failed”（无失败时逐字不变）。
export function groupTitle(seq: GroupSeqItem[]): string {
  const tools = seq.filter((s) => s.t === "tool").length;
  const thoughts = seq.filter((s) => s.t === "thought").length;
  const failed = seq.filter((s) => s.t === "tool" && s.item.isErr).length;
  const parts: string[] = [];
  if (tools > 0) parts.push(`${tools} tool${tools > 1 ? "s" : ""}`);
  if (thoughts > 0) parts.push(`${thoughts} thought${thoughts > 1 ? "s" : ""}`);
  if (failed > 0) parts.push(`${failed} failed`);
  return parts.join(", ") || "run";
}

// 折叠组展开体（唯一口径）：按 seq 原序逐条平铺，工具行无内层分组；
// 单条组（仅一个工具）或失败条默认打开该条输出。
export type GroupBodyItem =
  | { t: "thought"; text: string; key: string }
  | { t: "tool"; item: ToolItem; key: string; defaultOpen: boolean };

export function groupBody(seq: GroupSeqItem[]): GroupBodyItem[] {
  return seq.map((s) =>
    s.t === "thought"
      ? { t: "thought", text: s.text, key: s.key }
      : { t: "tool", item: s.item, key: s.key, defaultOpen: seq.length === 1 || s.item.isErr },
  );
}

export type SegPlanItem =
  | { t: "text"; text: string; key: string }
  | { t: "group"; seq: GroupSeqItem[]; key: string }
  | { t: "spawn"; key: string; name: string; args: string; resultText: string | null; resultIsErr: boolean; subthreadId: string; title: string }
  // 压缩落盘块：user 单块独占消息，插在压缩切分点（块前消息保留作展示历史）；此处只收 plan 段内顺序，渲染走压缩卡片。
  | {
      t: "compact";
      key: string;
      mode: "auto" | "soft" | "snapshot";
      before?: number;
      after?: number;
      at?: string;
      snapshotPath?: string;
      text: string;
    };

type ToolIndex = {
  results: Map<string, { text: string; isErr: boolean }>;
  callIds: Set<string>;
};

// 全量索引按 msgs 数组引用缓存（仿 streamKeys 的 msgSigCache）：约定 msgs 不可变、append 换新数组，
// 故同一引用必同一内容，跨段复用免每段重扫全量；新数组（含头部平移后的 slice）自然未命中、重建。
const toolIndexCache = new WeakMap<Message[], ToolIndex>();

function toolIndex(msgs: Message[]): ToolIndex {
  const hit = toolIndexCache.get(msgs);
  if (hit) return hit;
  // 扫全量而非段内：steer 等 user 消息可把 call 与 result 切到不同段，配对必须跨段（只读展示层分组，不动数据）。
  // ToolID.trim() 为空的块不进索引，防空 ID 在全量范围被全局串配；结果 first-wins 不变。
  const results = new Map<string, { text: string; isErr: boolean }>();
  const callIds = new Set<string>();
  for (let k = 0; k < msgs.length; k++) {
    const m = msgs[k];
    if (!m) continue;
    if (m.Role === "assistant") {
      for (const b of m.Blocks ?? []) {
        if (b.Kind !== "toolcall") continue;
        const id = (b.ToolID ?? "").trim();
        if (id) callIds.add(id);
      }
    } else if (m.Role === "tool") {
      for (const b of m.Blocks ?? []) {
        if (b.Kind !== "toolresult") continue;
        const id = (b.ToolID ?? "").trim();
        if (id && !results.has(id)) {
          results.set(id, { text: b.Text, isErr: b.IsErr });
        }
      }
    }
  }
  const idx: ToolIndex = { results, callIds };
  toolIndexCache.set(msgs, idx);
  return idx;
}

export function planSeg(msgs: Message[], start: number, end: number): SegPlanItem[] {
  const { results, callIds } = toolIndex(msgs);

  const items: SegPlanItem[] = [];
  // 同一段内相同内容块可能重复出现（同文本两次），签名后按出现次序消歧防 React 同 key 警告与串位。
  const seenKeys = new Map<string, number>();
  const uniq = (base: string): string => dedupeKey(base, seenKeys);
  let pendingSeq: GroupSeqItem[] = [];
  const flushGroup = () => {
    if (pendingSeq.length === 0) return;
    items.push({ t: "group", seq: [...pendingSeq], key: pendingSeq[0].key });
    pendingSeq = [];
  };

  for (let k = start; k < end; k++) {
    const m = msgs[k];
    // 压缩块是 user 消息：在 plan 段内按序收成卡片项（外层用户引用块不碰它）。
    if (m.Role === "user") {
      for (let bi = 0; bi < (m.Blocks ?? []).length; bi++) {
        const b = m.Blocks[bi];
        if (b.Kind !== "compact") continue;
        flushGroup();
        items.push({
          t: "compact",
          key: uniq(`c-${blockSig(b)}`),
          mode: b.Compact?.mode ?? "auto",
          ...(b.Compact?.before !== undefined ? { before: b.Compact.before } : {}),
          ...(b.Compact?.after !== undefined ? { after: b.Compact.after } : {}),
          ...(b.Compact?.at ? { at: b.Compact.at } : {}),
          ...(b.Compact?.snapshotPath ? { snapshotPath: b.Compact.snapshotPath } : {}),
          text: b.Text ?? "",
        });
      }
      continue;
    }
    if (m.Role === "assistant") {
      for (let bi = 0; bi < (m.Blocks ?? []).length; bi++) {
        const b = m.Blocks[bi];
        if ((b.Kind as string) === "reasoning_encrypted") continue;
        if (b.Kind === "reasoning" || b.Kind === "reasoning_summary") {
          if (!b.Text.trim()) continue;
          pendingSeq.push({ t: "thought", text: b.Text, key: uniq(blockSig(b)) });
          continue;
        }
        if (b.Kind === "text") {
          if (!b.Text.trim()) continue;
          flushGroup();
          items.push({ t: "text", text: b.Text, key: uniq(`t-${blockSig(b)}`) });
          continue;
        }
        if (b.Kind === "toolcall") {
          if ((b.Name || "").trim() === "spawn") {
            const sid = (b.ToolID ?? "").trim();
            const r = sid ? results.get(sid) : undefined;
            const info = parseSpawnResult(r?.text ?? "");
            flushGroup();
            items.push({
              t: "spawn",
              key: uniq(`sp-${blockSig(b)}`),
              name: (b.Name || "tool").trim(),
              args: b.Args,
              resultText: r ? r.text : null,
              resultIsErr: r ? r.isErr : false,
              subthreadId: info.subthreadId,
              title: info.title,
            });
            continue;
          }
          const name = (b.Name || "tool").trim();
          const tid = (b.ToolID ?? "").trim();
          const r = tid ? results.get(tid) : undefined;
          pendingSeq.push({
            t: "tool",
            key: uniq(blockSig(b)),
            item: { name, args: b.Args, output: r ? r.text : "(no result)", isErr: r ? r.isErr : false, pending: !r },
          });
          continue;
        }
      }
    } else if (m.Role === "tool") {
      // 已配对结果已在调用点并入 toolrun，不再展开；真孤儿（全量无 call，含空 ToolID）建成工具项自成一组，
      // 保住 IsErr 大方展示（失败红框/徽章/自动展开），禁止回退裸文本。先 flush 待合并组保序。
      const orphans = (m.Blocks ?? []).filter((b) => {
        if (b.Kind !== "toolresult") return false;
        const id = (b.ToolID ?? "").trim();
        return !id || !callIds.has(id);
      });
      if (orphans.length === 0) continue;
      flushGroup();
      // 同一条 tool 消息的多个孤儿合并一组：先入 pendingSeq，再整组 flush 成一个 group 项。
      for (const b of orphans) {
        pendingSeq.push({
          t: "tool",
          key: uniq(blockSig(b)),
          item: { name: (b.Name || "tool").trim(), args: b.Args || "", output: b.Text, isErr: b.IsErr, pending: false },
        });
      }
      flushGroup();
    }
  }
  flushGroup();
  return items;
}
