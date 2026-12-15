// 尾输入草稿（纯逻辑，不碰 React/TipTap）：按 threadId 存文档 JSON，切 Thread 不丢输入；
// 图片块的本地上传资源（File + objectURL）按 pid 登记并记所属 thread，切 Thread 不释放，
// 只有发成功、节点被删（gc）、或该 thread 草稿被丢弃时才 revoke。
import { log } from "../log";
import { saveThreadDraft } from "../api/client";
// 上传回调在切走后回来时改不到编辑器节点，走 patch() 补写该 thread 的草稿 JSON。

export interface DocNode {
  type?: string;
  text?: string;
  marks?: unknown;
  attrs?: Record<string, unknown>;
  content?: DocNode[];
}

export interface Doc {
  type?: string;
  content?: DocNode[];
}

interface DraftRes {
  threadId: string;
  file: File;
  url: string;
}

// 段落取文：text 直拼，hardBreak 还原换行，去尾留头（空段落提交时丢弃，开头空格/缩进保留）。
export function paragraphText(node: DocNode): string {
  const inline = Array.isArray(node.content) ? node.content : [];
  let s = "";
  for (const c of inline) {
    if (c.type === "hardBreak") s += "\n";
    else if (typeof c.text === "string") s += c.text;
  }
  return s.trimEnd();
}

const TERMINAL_TEXT_MAX_LINES = 200;
const TERMINAL_TEXT_MAX_CHARS = 12000;

// 终端选中文本进 Thread 前的规整：统一换行、去首尾空行；过长只留头尾各半
// （命令在头部、报错多在尾部，中间省略并标注，免得整段日志灌爆一条消息）。
function prepareTerminalText(raw: string): string {
  const lines = raw.replace(/\r\n?/g, "\n").split("\n");
  while (lines.length > 0 && lines[0].trim() === "") lines.shift();
  while (lines.length > 0 && lines[lines.length - 1].trim() === "") lines.pop();
  let kept = lines;
  if (lines.length > TERMINAL_TEXT_MAX_LINES) {
    const half = TERMINAL_TEXT_MAX_LINES / 2;
    kept = [
      ...lines.slice(0, half),
      `…（中间 ${lines.length - TERMINAL_TEXT_MAX_LINES} 行已省略）`,
      ...lines.slice(-half),
    ];
  }
  let text = kept.join("\n");
  if (text.length > TERMINAL_TEXT_MAX_CHARS) {
    text = text.slice(0, TERMINAL_TEXT_MAX_CHARS) + "\n…（选中内容过长，已截断）";
  }
  return text;
}

// 终端文本 -> 发进 Thread 的一条消息：围栏包住输出，免得日志里的 markdown 被当正文结构误读。
export function terminalMessageText(raw: string): string {
  const text = prepareTerminalText(raw);
  return text === "" ? "" : "终端输出：\n```text\n" + text + "\n```";
}

// 整段文本收成一个段落：行间用 hardBreak，paragraphText 提交时还原 \n，
// 仍是一块文本（逐行开段会拆成 N 个 text 块）。
function textParagraph(text: string): DocNode {
  const content: DocNode[] = [];
  text.split("\n").forEach((line, i) => {
    if (i > 0) content.push({ type: "hardBreak" });
    if (line !== "") content.push({ type: "text", text: line });
  });
  return { type: "paragraph", content };
}

// 有实质内容才算草稿：非空段落或图片块；全是空段落即视为空文档。
export function hasBlocks(doc: Doc): boolean {
  const content = Array.isArray(doc.content) ? doc.content : [];
  return content.some((n) => n.type === "image" || (n.type === "paragraph" && paragraphText(n) !== ""));
}

// 段落去 marks：富文本粘贴/旧草稿可能带 bold/link 等 marks，输入位已禁这些 marks，
// 装回/落盘前剥掉只留 text/hardBreak 字面内容；无 content 原样返回，不改原节点。
export function paragraphWithoutMarks(n: DocNode): DocNode {
  if (!Array.isArray(n.content)) return n;
  return {
    ...n,
    content: n.content.map((c) => {
      const copy: DocNode = { ...c };
      delete copy.marks;
      return copy;
    }),
  };
}

// 整档顶层去 marks：段落走 paragraphWithoutMarks，图片原样；返回新 doc + 新 content 数组，不改原对象。
export function stripDocMarks(doc: Doc): Doc {
  return {
    ...doc,
    content: (doc.content ?? []).map((n) => (n.type === "paragraph" ? paragraphWithoutMarks(n) : n)),
  };
}

// 后端可存形态：只留文本段 + 已上传图片（有 attId 才重载得了）；
// 没传完/失败的本地 blob 图重载也恢复不了 File，直接丢掉（内存草稿仍留着等上传完再存）。
// 空文档回 null（=清掉后端草稿）。
export function toPersistableDoc(doc: Doc | undefined): Doc | null {
  if (!doc || !hasBlocks(doc)) return null;
  const kept: DocNode[] = [];
  for (const n of doc.content ?? []) {
    if (n.type === "paragraph") {
      kept.push(paragraphWithoutMarks(n));
    } else if (n.type === "image") {
      const attId = (n.attrs as Record<string, unknown> | undefined)?.attId;
      if (typeof attId === "string" && attId !== "") {
        const attrs = { ...n.attrs, uploading: false, error: null };
        kept.push({ ...n, attrs });
      }
    }
  }
  const out: Doc = { ...doc, content: kept };
  return hasBlocks(out) ? out : null;
}

function walk(node: DocNode, fn: (n: DocNode) => boolean): boolean {
  if (fn(node)) return true;
  for (const c of node.content ?? []) {
    if (walk(c, fn)) return true;
  }
  return false;
}

// 按 pid 改草稿里的图片节点属性；找不到（节点已删）返回 false。
function patchImageAttrs(doc: Doc, pid: number, attrs: Record<string, unknown>): boolean {
  return walk(doc as DocNode, (n) => {
    if (n.type !== "image" || n.attrs?.pid !== pid) return false;
    n.attrs = { ...n.attrs, ...attrs };
    return true;
  });
}

function revoke(url: string): void {
  if (typeof URL === "undefined" || typeof URL.revokeObjectURL !== "function") return;
  try {
    URL.revokeObjectURL(url);
  } catch (e) {
    log.debug("draft.revoke_failed", "释放 objectURL 失败（重复释放可忽略）", e);
    // 忽略重复释放
  }
}

export class TailDraftStore {
  private docs = new Map<string, Doc>();
  private res = new Map<number, DraftRes>();

  // 存草稿：空文档即删条目（切回时为空）。
  save(threadId: string, doc: Doc): void {
    if (hasBlocks(doc)) this.docs.set(threadId, doc);
    else this.docs.delete(threadId);
  }

  load(threadId: string): Doc | undefined {
    return this.docs.get(threadId);
  }

  // 把外部文本（如终端选中）追加进该 Thread 草稿并回该份文档（供调用方落盘）：
  // 已有实质内容先空一段隔开，追加段恒为一个段落节点。
  // 追加恒在末尾：可编辑的只有尾块草稿，提交即封存成历史、不可更改——任何插入只能进尾部，绝不回写已提交的历史块。
  appendText(threadId: string, text: string): Doc {
    const prev = this.load(threadId);
    const content: DocNode[] = prev?.content ? [...prev.content] : [];
    if (content.length > 0 && hasBlocks({ type: "doc", content })) {
      content.push({ type: "paragraph", content: [] });
    }
    content.push(textParagraph(text));
    const doc: Doc = { type: "doc", content };
    this.save(threadId, doc);
    return doc;
  }

  // 丢草稿并释放该 thread 名下全部本地图片资源（发送成功后清场）。
  // 直接迭代 Map：删当前条目对迭代器安全，不必先摊平成数组快照。
  drop(threadId: string): void {
    this.docs.delete(threadId);
    for (const [pid, r] of this.res) {
      if (r.threadId === threadId) this.dropRes(pid);
    }
  }

  addRes(pid: number, threadId: string, file: File, url: string): void {
    this.res.set(pid, { threadId, file, url });
  }

  getRes(pid: number): DraftRes | undefined {
    return this.res.get(pid);
  }

  dropRes(pid: number): void {
    const r = this.res.get(pid);
    if (!r) return;
    revoke(r.url);
    this.res.delete(pid);
  }

  // 节点删除后的回收：只动本 thread 且已不在文档里的 pid。
  gc(threadId: string, live: ReadonlySet<number>): void {
    for (const [pid, r] of this.res) {
      if (r.threadId === threadId && !live.has(pid)) this.dropRes(pid);
    }
  }

  // 补写草稿（上传回调在切走后回来）：该 thread 的草稿里找不到 pid 即 false。
  patch(threadId: string, pid: number, attrs: Record<string, unknown>): boolean {
    const doc = this.docs.get(threadId);
    if (!doc) return false;
    return patchImageAttrs(doc, pid, attrs);
  }
}

// 按调用顺序串行执行异步写：上一个落盘 resolve/reject 后才发下一个，
// fire-and-forget 也不丢序。发送成功后的清空 PUT 永远排在文本 PUT 之后，
// 文本不会后落盘复活（Cmd+Enter 残留主因）。
export function createSequencedSaver<T>(fn: (arg: T) => Promise<unknown>): (arg: T) => Promise<void> {
  let tail: Promise<void> = Promise.resolve();
  return (arg: T) => {
    const run = tail.then(() => fn(arg));
    tail = run.then(
      () => undefined,
      () => undefined,
    );
    return tail;
  };
}

// 线程已删（ApiError.status===404 或旧文案兜底 “不存在”/“-> 404”）：内存草稿一并作废，免得反复 PUT 同一个已删 id。
// 网络抖动为 “后端不可达：…”/5xx，绝不命中，防放大成误删。
export function isThreadGoneError(err: unknown): boolean {
  if (err instanceof Error && (err as { status?: unknown }).status === 404) return true;
  const msg = err instanceof Error ? err.message : String(err ?? "");
  return /\b404\b/.test(msg) || msg.includes("不存在");
}

// 单例：草稿要跨 BlockStream 重挂载存活（切到空态再回来仍接得上）。
export const tailDrafts = new TailDraftStore();

// 后端草稿落盘串行队列（模块单例，必须在 tailDrafts 单例之后初始化）：
// 节流 PUT、切走刷盘、发送成功清空、终端插入都走同一队列，
// 清空永远排在文本之后，文本 PUT 不会后落盘复活（Cmd+Enter 残留主因）。
const draftSaver = createSequencedSaver<{ tid: string; doc: Doc | undefined }>(({ tid, doc }) => {
  if (!tid) return Promise.resolve();
  const payload = toPersistableDoc(doc);
  return saveThreadDraft(tid, payload as unknown as Record<string, unknown> | null).catch((e: unknown) => {
    // 不打断输入：下次节流重试；线程已删（404/不存在）则内存草稿一并作废，
    // 免得对着已删 id 反复 PUT（删 Thread那一下的刷盘 404 即此类，无害）；其余 warn 留痕转发后端。
    if (isThreadGoneError(e)) { log.debug("input.draft_save_thread_gone", "草稿保存时Thread 已删，丢弃内存草稿 tid=" + tid, e); tailDrafts.drop(tid); }
    else log.warn("input.draft_save_failed", `草稿保存失败（将重试）tid=${tid}`, e);
  });
});

export function persistThreadDraft(tid: string, doc: Doc | undefined): Promise<void> {
  if (!tid) return Promise.resolve();
  return draftSaver({ tid, doc });
}
