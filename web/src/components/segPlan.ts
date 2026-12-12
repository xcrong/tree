import type { Message } from "../types";
import type { ToolItem } from "./toolrun";
import { log } from "../log";
import { blockSig, dedupeKey } from "../utils/streamKeys";

// segPlan：ThreadHistory 段内渲染计划纯函数（无 React），折叠组按正文隔断：
// 两段正文之间的思考+工具（跨多条 assistant 消息）合为一组，遇正文/spawn/孤儿/段尾才 flush。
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

// 折叠组标题（唯一口径）：纯工具为 “N tools”，混思考为 “N tools, M thoughts”。
export function groupTitle(seq: GroupSeqItem[]): string {
  const tools = seq.filter((s) => s.t === "tool").length;
  const thoughts = seq.filter((s) => s.t === "thought").length;
  const parts: string[] = [];
  if (tools > 0) parts.push(`${tools} tool${tools > 1 ? "s" : ""}`);
  if (thoughts > 0) parts.push(`${thoughts} thought${thoughts > 1 ? "s" : ""}`);
  return parts.join(", ") || "run";
}

// 折叠组展开体（唯一口径）：按 seq 原序逐条平铺，工具行无内层分组；
// 单条组（仅一个工具）展开即默认打开该条输出。
export type GroupBodyItem =
  | { t: "thought"; text: string; key: string }
  | { t: "tool"; item: ToolItem; key: string; defaultOpen: boolean };

export function groupBody(seq: GroupSeqItem[]): GroupBodyItem[] {
  return seq.map((s) =>
    s.t === "thought"
      ? { t: "thought", text: s.text, key: s.key }
      : { t: "tool", item: s.item, key: s.key, defaultOpen: seq.length === 1 },
  );
}

export type SegPlanItem =
  | { t: "text"; text: string; key: string }
  | { t: "group"; seq: GroupSeqItem[]; key: string }
  | { t: "spawn"; key: string; name: string; args: string; resultText: string | null; resultIsErr: boolean; subthreadId: string; title: string }
  | { t: "orphan"; texts: string[]; key: string }
  // 压缩落盘块：user 单块独占消息，恒在流首；此处只收 plan 段内顺序，渲染走压缩卡片。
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

export function planSeg(msgs: Message[], start: number, end: number): SegPlanItem[] {
  // 先扫段内结果：按 ToolID 配对供 toolrun 回填与 spawn 卡回填（只读展示层分组，不动数据）。
  const results = new Map<string, { text: string; isErr: boolean }>();
  const callIds = new Set<string>();
  for (let k = start; k < end; k++) {
    const m = msgs[k];
    if (m.Role === "assistant") {
      for (const b of m.Blocks ?? []) {
        if (b.Kind === "toolcall") callIds.add(b.ToolID);
      }
    } else if (m.Role === "tool") {
      for (const b of m.Blocks ?? []) {
        if (b.Kind === "toolresult" && !results.has(b.ToolID)) {
          results.set(b.ToolID, { text: b.Text, isErr: b.IsErr });
        }
      }
    }
  }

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
            const r = results.get(b.ToolID);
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
          const r = results.get(b.ToolID);
          pendingSeq.push({
            t: "tool",
            key: uniq(blockSig(b)),
            item: { name, args: b.Args, output: r ? r.text : "(no result)", isErr: r ? r.isErr : false },
          });
          continue;
        }
      }
    } else if (m.Role === "tool") {
      // 已配对结果已在调用点并入 toolrun，不再展开；孤儿回退代码块（先 flush 待合并组保序）。
      const orphans = (m.Blocks ?? []).filter((b) => b.Kind === "toolresult" && !callIds.has(b.ToolID));
      if (orphans.length === 0) continue;
      flushGroup();
      items.push({ t: "orphan", texts: orphans.map((b) => b.Text), key: uniq(`o-${blockSig(orphans[0])}`) });
    }
  }
  flushGroup();
  return items;
}
