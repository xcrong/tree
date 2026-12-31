import type { AskOption, Message } from "../types";
import { toolDescription, type ToolItem } from "./toolrun";
import { log } from "../log";
import { blockSig, dedupeKey } from "../utils/streamKeys";

// segPlan：ThreadHistory 段内渲染计划纯函数（无 React），折叠组按正文隔断：
// 两段正文之间的思考+工具（跨多条 assistant 消息）合为一组，遇正文/spawn/段尾才 flush。
// 已配对 toolresult 在调用点并入 toolrun；未配对的直接跳过——后端保证 call/result 同侧，
// 旧版在这里伪造 `$ tool` 卡片，反被误认成一个真实工具。
// spawn 配对结果 JSON：{subthreadId,title,taskId}，只认后端实际写出的 subthreadId/title。
// 失败结果是纯文本错误（限流/缺参/归档禁开子等，后端 runSpawnTool 口径）、pending 时为空：
// 都是预期无配对（SegView 回退普通卡显原文），不告警；只有形似成功载荷的坏 JSON 才告警。
export function parseSpawnResult(text: string): { subthreadId: string; title: string } {
  if (!text.trim().startsWith("{")) return { subthreadId: "", title: "" };
  try {
    const v: unknown = JSON.parse(text);
    if (typeof v !== "object" || v === null) return { subthreadId: "", title: "" };
    const r = v as Record<string, unknown>;
    const sid = typeof r.subthreadId === "string" ? r.subthreadId : "";
    const title = typeof r.title === "string" ? r.title : "";
    return { subthreadId: sid, title };
  } catch (e) {
    log.warn("segplan.spawn_result_parse_failed", "spawn 结果解析失败，按无配对处理", e);
    return { subthreadId: "", title: "" };
  }
}

// ask_user 调用参数解析（卡片渲染的兜底数据源）：待答时以 thread.pendingAsk 后端真值为准，
// 已答/作废后 pendingAsk 已清，问题与选项只能从落盘 toolcall 的 Args 还原——故解析必须宽容：
// 半截/脏 JSON 回空问题+空选项，卡片降级为纯状态行，不编造问题正文。
export function parseAskArgs(args: string): { question: string; options: AskOption[]; allowFreeText: boolean } {
  try {
    const v: unknown = JSON.parse(args);
    if (typeof v !== "object" || v === null) return { question: "", options: [], allowFreeText: false };
    const r = v as Record<string, unknown>;
    const question = typeof r.question === "string" ? r.question : "";
    const options: AskOption[] = [];
    if (Array.isArray(r.options)) {
      for (const o of r.options) {
        if (typeof o !== "object" || o === null) continue;
        const or = o as Record<string, unknown>;
        if (typeof or.label !== "string" || or.label === "") continue;
        options.push({
          label: or.label,
          ...(typeof or.description === "string" && or.description !== "" ? { description: or.description } : {}),
        });
      }
    }
    return { question, options, allowFreeText: r.allowFreeText === true };
  } catch {
    return { question: "", options: [], allowFreeText: false };
  }
}

// ask_user 结果解析：点选 {answer,optionIndex} / 自由输入 {answer,freeText:true} /
// 作废 {void:true,note}（用户没答直接发新消息）；IsErr 结果（中断收尾）由调用方按 isErr 判，不进这里。
// 解析不出（校验失败的纯文本错误等）回 null，卡片显原文不猜状态。
export type AskOutcome =
  | { kind: "picked"; answer: string; optionIndex: number }
  | { kind: "freeText"; answer: string }
  | { kind: "void" };

export function parseAskResult(text: string): AskOutcome | null {
  if (!text.trim().startsWith("{")) return null;
  try {
    const v: unknown = JSON.parse(text);
    if (typeof v !== "object" || v === null) return null;
    const r = v as Record<string, unknown>;
    if (r.void === true) return { kind: "void" };
    if (typeof r.answer !== "string") return null;
    if (r.freeText === true) return { kind: "freeText", answer: r.answer };
    if (typeof r.optionIndex === "number" && Number.isInteger(r.optionIndex)) {
      return { kind: "picked", answer: r.answer, optionIndex: r.optionIndex };
    }
    return null;
  } catch {
    return null;
  }
}

export type GroupSeqItem =
  | { t: "thought"; text: string; key: string }
  | { t: "tool"; item: ToolItem; key: string };

// 折叠组标题（唯一口径）：按工具名分桶计数（mcp_* 一律并成 mcp），多得排前、同数按首次出现，
// 如 “6 execs, 5 codemodes, 2 reads, 1 mcp”；思考接在后面，有失败条时末尾追加 “N failed”。
// 报名字而非总数：一眼看出这一组主要在干什么，不必展开翻。
export function groupTitle(seq: GroupSeqItem[]): string {
  // 单工具组直接用人话 description 当标题（没有才回计数口径）；多工具组仍计数，
  // 逐条 description 在展开后的工具行头部看。
  const toolsOnly = seq.filter((s) => s.t === "tool");
  if (toolsOnly.length === 1 && seq.length === 1) {
    const desc = toolDescription(toolsOnly[0].item);
    if (desc) return desc;
  }
  const counts = new Map<string, number>();
  let thoughts = 0;
  let failed = 0;
  for (const s of seq) {
    if (s.t === "thought") {
      thoughts++;
      continue;
    }
    // MCP 注册名一律 mcp_<server>_<tool>（internal/mcp/manager.go），展示上不分服务器，统一计 mcps。
    const kind = s.item.name.startsWith("mcp_") ? "mcp" : s.item.name || "tool";
    counts.set(kind, (counts.get(kind) ?? 0) + 1);
    if (s.item.isErr) failed++;
  }
  const parts: string[] = [];
  // sort 稳定：同数的桶保持首次出现序，同输入必同标题。
  for (const [kind, n] of [...counts].sort((a, b) => b[1] - a[1])) parts.push(`${n} ${plural(kind, n)}`);
  if (thoughts > 0) parts.push(`${thoughts} ${plural("thought", thoughts)}`);
  if (failed > 0) parts.push(`${failed} failed`);
  return parts.join(", ") || "run";
}

const plural = (word: string, n: number) => `${word}${n > 1 ? (/(?:s|x|z|ch|sh)$/.test(word) ? "es" : "s") : ""}`;

// 折叠组展开体（唯一口径）：按 seq 原序逐条平铺，工具行无内层分组；
// 单条组（仅一个工具）或失败条默认打开该条输出。
type GroupBodyItem =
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
  // ask_user 问题卡：同 spawn 一样 flush 折叠组、独占一行留在调用处（线性时间流）；
  // callId 与 thread.pendingAsk.toolCallId 对位判可答态，resultText 为空=尚无结果（挂起/等待同步）。
  | {
      t: "ask";
      key: string;
      callId: string;
      question: string;
      options: AskOption[];
      allowFreeText: boolean;
      resultText: string | null;
      resultIsErr: boolean;
    }
  // 压缩落盘块：user 单块独占消息，压缩发生时追加在流尾；此处只收 plan 段内顺序，渲染走压缩卡片。
  | {
      t: "compact";
      key: string;
      mode: "local" | "auto" | "soft" | "snapshot";
      before?: number;
      after?: number;
      at?: string;
      snapshotPath?: string;
      archivePath?: string;
      frames?: number;
      omittedChars?: number;
      text: string;
    };

type ToolIndex = {
  results: Map<string, { text: string; isErr: boolean; attId: string; mime: string }>;
};

// 全量索引按 msgs 数组引用缓存（仿 streamKeys 的 msgSigCache）：约定 msgs 不可变、append 换新数组，
// 故同一引用必同一内容，跨段复用免每段重扫全量；新数组（含头部平移后的 slice）自然未命中、重建。
const toolIndexCache = new WeakMap<Message[], ToolIndex>();

function toolIndex(msgs: Message[]): ToolIndex {
  const hit = toolIndexCache.get(msgs);
  if (hit) return hit;
  // 扫全量而非段内：steer 等 user 消息可把 call 与 result 切到不同段，配对必须跨段（只读展示层分组，不动数据）。
  // ToolID.trim() 为空的块不进索引，防空 ID 在全量范围被全局串配；结果 first-wins 不变。
  const results = new Map<string, { text: string; isErr: boolean; attId: string; mime: string }>();
  for (let k = 0; k < msgs.length; k++) {
    const m = msgs[k];
    if (!m) continue;
    if (m.Role === "tool") {
      for (const b of m.Blocks ?? []) {
        if (b.Kind !== "toolresult") continue;
        const id = (b.ToolID ?? "").trim();
        if (id && !results.has(id)) {
          results.set(id, { text: b.Text, isErr: b.IsErr, attId: (b.Name ?? "").trim(), mime: (b.Args ?? "").trim() });
        }
      }
    }
  }
  const idx: ToolIndex = { results };
  toolIndexCache.set(msgs, idx);
  return idx;
}

export function planSeg(msgs: Message[], start: number, end: number): SegPlanItem[] {
  const { results } = toolIndex(msgs);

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
          ...(b.Compact?.archivePath ? { archivePath: b.Compact.archivePath } : {}),
          ...(b.Compact?.frames ? { frames: b.Compact.frames } : {}),
          ...(b.Compact?.omittedChars ? { omittedChars: b.Compact.omittedChars } : {}),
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
          const name = (b.Name ?? "").trim();
          if (!name) {
            // 名称缺失是坏数据：不伪造 "tool" 卡片，跳过（配对结果也不会被引用）。
            continue;
          }
          if (name === "spawn") {
            const sid = (b.ToolID ?? "").trim();
            const r = sid ? results.get(sid) : undefined;
            const info = parseSpawnResult(r?.text ?? "");
            flushGroup();
            items.push({
              t: "spawn",
              key: uniq(`sp-${blockSig(b)}`),
              name,
              args: b.Args,
              resultText: r ? r.text : null,
              resultIsErr: r ? r.isErr : false,
              subthreadId: info.subthreadId,
              title: info.title,
            });
            continue;
          }
          if (name === "ask_user") {
            const aid = (b.ToolID ?? "").trim();
            const r = aid ? results.get(aid) : undefined;
            const parsed = parseAskArgs(b.Args);
            flushGroup();
            items.push({
              t: "ask",
              key: uniq(`ask-${blockSig(b)}`),
              callId: aid,
              question: parsed.question,
              options: parsed.options,
              allowFreeText: parsed.allowFreeText,
              resultText: r ? r.text : null,
              resultIsErr: r ? r.isErr : false,
            });
            continue;
          }
          const tid = (b.ToolID ?? "").trim();
          const r = tid ? results.get(tid) : undefined;
          const imgRef = r?.attId.startsWith("att_") && r.mime.startsWith("image/");
          pendingSeq.push({
            t: "tool",
            key: uniq(blockSig(b)),
            item: {
              name,
              args: b.Args,
              output: r ? r.text : "(no result)",
              isErr: r ? r.isErr : false,
              startedAt: m.At,
              pending: !r,
              // toolresult 图片附件引用（Name=attID, Args=mime）；非图块不带，口径同 user image 块。
              attId: imgRef ? r?.attId : undefined,
              mime: imgRef ? r?.mime : undefined,
            },
          });
          continue;
        }
      }
    }
  }
  flushGroup();
  return items;
}
