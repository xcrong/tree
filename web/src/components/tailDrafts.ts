// 尾输入草稿（纯逻辑，不碰 React/TipTap）：按 threadId 存文档 JSON，切 Thread 不丢输入；
// 图片块的本地上传资源（File + objectURL）按 pid 登记并记所属 thread，切 Thread 不释放，
// 只有发成功、节点被删（gc）、或该 thread 草稿被丢弃时才 revoke。
import { log } from "../log";
import type { PromptQuote } from "../api/client";
import { saveThreadDraft } from "../api/client";
import { codeBlockToMarkdown } from "./pasteFence";
import { QUOTE_NODE, quoteAttrsToPrompt, quoteNodeAttrs, quotePromptText, sanitizeQuoteAttrs } from "./quoteBlock";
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

// 段落取文（提交/草稿空判的唯一出口）：序列化成 markdown 文本，hardBreak 还原换行，
// 去尾留头（空段落提交时丢弃，开头空格/缩进保留）。
// 不做 markdown 转义：这是喂给模型的纯文本，转义会污染原意；历史侧本来就按 markdown 渲染。
// 包裹顺序固定：code 独占（GFM 代码段内不解析其它标记，故有 code 时忽略 bold/italic/strike，
// 链接仍在外层）→ 由内向外 italic、bold、strike → link 最外层 [text](href)。
function inlineText(c: DocNode): string {
  if (c.type === "hardBreak") return "\n";
  if (typeof c.text !== "string" || c.text === "") return "";
  // 全空白文本不包裹任何标记（含链接）：CommonMark 里「定界符紧跟空白」不成立，包了只会
  // 字面渲染出星号/反引号；更要紧的是 paragraphText 是 hasBlocks 的判空口径，包上定界符后
  // trimEnd 再也剥不干净，纯空白段落会被当成有内容提交出去。
  if (c.text.trim() === "") return c.text;
  let bold = false;
  let italic = false;
  let strike = false;
  let code = false;
  let href: string | null = null;
  if (Array.isArray(c.marks)) {
    for (const raw of c.marks) {
      if (typeof raw !== "object" || raw === null) continue;
      const m = raw as { type?: unknown; attrs?: { href?: unknown } };
      if (m.type === "bold") bold = true;
      else if (m.type === "italic") italic = true;
      else if (m.type === "strike") strike = true;
      else if (m.type === "code") code = true;
      else if (m.type === "link" && href === null && typeof m.attrs?.href === "string" && m.attrs.href !== "") href = m.attrs.href;
    }
  }
  let s = c.text;
  if (code) {
    // 文本含反引号时单反引号会提前闭合，双反引号+两端空格是 CommonMark 口径，
    // 解析时剥掉配对空格后原文可还原；无反引号保持单反引号的紧凑形态。
    // code 不提出首尾空白：代码段单侧空白合法且原样保留，提出去会改变样式范围与语义。
    s = s.includes("`") ? "`` " + s + " ``" : "`" + s + "`";
  } else {
    // 首尾空白提到定界符外：`** b**` 在 CommonMark 里不是强调（定界符后不能紧跟空白），
    // 会把星号字面渲染到历史里；提出去语义不变，强调只作用在非空白部分。
    const lead = /^\s+/.exec(s)?.[0] ?? "";
    const rest = s.slice(lead.length);
    const trail = /\s+$/.exec(rest)?.[0] ?? "";
    let w = trail ? rest.slice(0, rest.length - trail.length) : rest;
    if (italic) w = `*${w}*`;
    if (bold) w = `**${w}**`;
    if (strike) w = `~~${w}~~`;
    s = lead + w + trail;
  }
  if (href !== null) s = `[${s}](${href})`;
  return s;
}

export function paragraphText(node: DocNode): string {
  const inline = Array.isArray(node.content) ? node.content : [];
  let s = "";
  for (const c of inline) s += inlineText(c);
  return s.trimEnd();
}

// 代码块取文：只认 text 子节点拼原文（marks 在代码块里无意义、schema 本就禁），
// 再走围栏序列化；空/纯空白回空串与段落口径一致，免得围栏骨架被当正文发出去。
export function codeBlockText(node: DocNode): string {
  const inline = Array.isArray(node.content) ? node.content : [];
  let raw = "";
  for (const c of inline) {
    if (c.type === "text" && typeof c.text === "string") raw += c.text;
  }
  if (raw.trim() === "") return "";
  const lang = node.attrs?.language;
  return codeBlockToMarkdown(raw, typeof lang === "string" && lang !== "" ? lang : undefined);
}

// 块 → 提交文本的唯一出口：段落走 paragraphText、代码块走围栏、引用块走引文+评论，
// 其余（图片等）回空串。hasBlocks/toPersistableDoc 全走这里，免得各调用点再各写一遍类型分支后漏改；
// 提交时引用块另走 PromptBlock{kind:"quote"}（见 submit），不经这里的文本。
export function blockToPromptText(node: DocNode): string {
  if (node.type === "paragraph") return paragraphText(node);
  if (node.type === "codeBlock") return codeBlockText(node);
  if (node.type === QUOTE_NODE) {
    const prompt = quoteAttrsToPrompt(node.attrs);
    return prompt ? quotePromptText(prompt) : "";
  }
  return "";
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

// 有实质内容才算草稿：非空段落/非空代码块或图片块；全是空段落即视为空文档。
export function hasBlocks(doc: Doc): boolean {
  const content = Array.isArray(doc.content) ? doc.content : [];
  return content.some((n) => n.type === "image" || blockToPromptText(n) !== "");
}

// 草稿规整：只保留本版编辑器认得的五个行内 marks（bold/italic/strike/code/link）。
// 为什么过滤而不是剥离：旧盘草稿无 marks 须原样通过，新盘/未来版本可能带本版 schema
// 不认的 mark 或结构非法的 mark 条目，整档装回会因未知 mark 失败，故未知/非法条目丢弃、
// 合法 mark 保留；link 缺合法 href 时一并丢弃（无目标的链接装回只会变成坏链）。不改原节点。
const VALID_MARKS = new Set(["bold", "italic", "strike", "code", "link"]);

function sanitizeMarks(raw: unknown): Record<string, unknown>[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const out: Record<string, unknown>[] = [];
  for (const item of raw) {
    if (typeof item !== "object" || item === null) continue;
    const m = item as { type?: unknown; attrs?: unknown };
    if (typeof m.type !== "string" || !VALID_MARKS.has(m.type)) continue;
    if (m.type === "link") {
      const attrs = typeof m.attrs === "object" && m.attrs !== null ? (m.attrs as Record<string, unknown>) : null;
      if (!attrs || typeof attrs.href !== "string" || attrs.href === "") continue;
      out.push({ type: "link", attrs: { ...attrs } });
    } else {
      out.push({ type: m.type });
    }
  }
  return out.length > 0 ? out : undefined;
}

export function sanitizeParagraphMarks(n: DocNode): DocNode {
  if (!Array.isArray(n.content)) return n;
  return {
    ...n,
    content: n.content.map((c) => {
      const copy: DocNode = { ...c };
      const marks = sanitizeMarks(c.marks);
      if (marks) copy.marks = marks;
      else delete copy.marks;
      return copy;
    }),
  };
}

// 代码块规整：schema 是 marks:"" 的 text*，任何 mark 或非 text 子节点装回都会坏档，
// 故带 mark 的 text 降级成纯文本（保内容）、hardBreak 降回换行字符、其余子节点丢弃；
// language 非字符串一并丢掉，免得脏 attrs 进编辑器后渲染成坏类名。
export function sanitizeCodeBlockMarks(n: DocNode): DocNode {
  let raw = "";
  for (const c of Array.isArray(n.content) ? n.content : []) {
    if (c?.type === "text" && typeof c.text === "string") raw += c.text;
    else if (c?.type === "hardBreak") raw += "\n";
  }
  const lang = n.attrs?.language;
  const content: DocNode[] = raw === "" ? [] : [{ type: "text", text: raw }];
  return typeof lang === "string" && lang !== ""
    ? { type: "codeBlock", attrs: { language: lang }, content }
    : { type: "codeBlock", content };
}

// 整档规整：段落走 sanitizeParagraphMarks、代码块走 sanitizeCodeBlockMarks，图片原样；
// 返回新 doc + 新 content 数组，不改原对象。
export function sanitizeDocMarks(doc: Doc): Doc {
  return {
    ...doc,
    content: (doc.content ?? []).map((n) =>
      n.type === "paragraph" ? sanitizeParagraphMarks(n) : n.type === "codeBlock" ? sanitizeCodeBlockMarks(n) : n,
    ),
  };
}

// 后端可存形态：只留文本段 + 代码块 + 已上传图片（有 attId 才重载得了）；
// 没传完/失败的本地 blob 图重载也恢复不了 File，直接丢掉（内存草稿仍留着等上传完再存）。
// 空文档回 null（=清掉后端草稿）。
export function toPersistableDoc(doc: Doc | undefined): Doc | null {
  if (!doc || !hasBlocks(doc)) return null;
  const kept: DocNode[] = [];
  for (const n of doc.content ?? []) {
    if (n.type === "paragraph") {
      kept.push(sanitizeParagraphMarks(n));
    } else if (n.type === "codeBlock") {
      const clean = sanitizeCodeBlockMarks(n);
      // 空代码块不落盘：盘上留一只空灰盒装回也只是占位，判空口径与提交时一致。
      if (blockToPromptText(clean) !== "") kept.push(clean);
    } else if (n.type === "image") {
      const attId = (n.attrs as Record<string, unknown> | undefined)?.attId;
      if (typeof attId === "string" && attId !== "") {
        const attrs = { ...n.attrs, uploading: false, error: null };
        kept.push({ ...n, attrs });
      }
    } else if (n.type === QUOTE_NODE) {
      // 引用块：attrs 逐字段规整（引文/评论必填），脏块不落盘。
      const attrs = sanitizeQuoteAttrs(n.attrs);
      if (attrs) kept.push({ type: QUOTE_NODE, attrs });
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

// 「在已有 doc 后面追加一段文本」的节点拼装唯一口径（纯函数）：
// 已有实质内容（hasBlocks）先塞一个空段落隔开，再追加 textParagraph 的段落；
// 无草稿/无实质内容不塞分隔——空草稿在 store 里本就不存在（save 删空档），
// 若沿用其 content 只会平白多出一只空段，与 appendText 落盘形态不一致。
// prev.content 只浅拷数组、不改原节点；store 落盘与编辑器尾部插入（取新增尾巴节点）共用这一份规则。
export function appendTextNodes(prev: Doc | undefined, text: string): Doc {
  const content: DocNode[] = prev?.content ? [...prev.content] : [];
  if (content.length > 0 && hasBlocks({ type: "doc", content })) {
    content.push({ type: "paragraph", content: [] });
  }
  content.push(textParagraph(text));
  return { type: "doc", content };
}

// 「在已有 doc 后面追加一个引用块节点」：分隔规则与 appendTextNodes 同口径（有实质内容先塞空段落），
// store 落盘与编辑器尾部插入共用这一份拼装。
export function appendQuoteNodes(prev: Doc | undefined, quote: PromptQuote): Doc {
  const content = prev?.content ? [...prev.content] : [];
  const attrs = quoteNodeAttrs(quote);
  // 脏块（引文/评论为空）不进编辑器：卡片能显示却发不出去、刷新又被 toPersistableDoc 丢掉，成僵尸块。
  if (!quoteAttrsToPrompt(attrs)) return { type: "doc", content };
  if (content.length > 0 && hasBlocks({ type: "doc", content })) {
    content.push({ type: "paragraph", content: [] });
  }
  content.push({ type: QUOTE_NODE, attrs: { ...attrs } });
  // 尾随空段落必不可少：引用块是块级 atom，文档以它结尾时 focus("end") 会选成该块的 NodeSelection，
  // 首次按键（replaceSelectionWith）直接把整块删掉（仓内图片粘贴处踩过同款）。
  content.push({ type: "paragraph", content: [] });
  return { type: "doc", content };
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

  // 把外部文本（如终端选中、选区引用）追加进该 Thread 草稿并回该份文档（供调用方落盘），
  // 节点拼装统一走 appendTextNodes（已挂载编辑器的尾部追加复用同一口径，勿在此另写一份分隔规则）。
  // 追加恒在末尾：可编辑的只有尾块草稿，提交即封存成历史、不可更改——任何插入只能进尾部，绝不回写已提交的历史块。
  appendText(threadId: string, text: string): Doc {
    const doc = appendTextNodes(this.load(threadId), text);
    this.save(threadId, doc);
    return doc;
  }

  // 把引用块追加进该 Thread 草稿并回该份文档（编辑器未挂载时的回落路径）。
  // 正常路径是编辑器挂载时走 tailInsert 直接进文档（onUpdate 会写回 store），这里只兜「编辑器不在场」；
  // 若编辑器其实在，它下一次 onUpdate/卸载 flush 会用编辑器内容覆盖 store，故 caller 只在无编辑器时调。
  appendQuote(threadId: string, quote: PromptQuote): Doc {
    const doc = appendQuoteNodes(this.load(threadId), quote);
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
