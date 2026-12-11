// 尾输入草稿（纯逻辑，不碰 React/TipTap）：按 threadId 存文档 JSON，切 Thread 不丢输入；
// 图片块的本地上传资源（File + objectURL）按 pid 登记并记所属 thread，切 Thread 不释放，
// 只有发成功、节点被删（gc）、或该 thread 草稿被丢弃时才 revoke。
import { log } from "../log";
// 上传回调在切走后回来时改不到编辑器节点，走 patch() 补写该 thread 的草稿 JSON。

export interface DocNode {
  type?: string;
  text?: string;
  attrs?: Record<string, unknown>;
  content?: DocNode[];
}

export interface Doc {
  type?: string;
  content?: DocNode[];
}

export interface DraftRes {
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

// 有实质内容才算草稿：非空段落或图片块；全是空段落即视为空文档。
export function hasBlocks(doc: Doc): boolean {
  const content = Array.isArray(doc.content) ? doc.content : [];
  return content.some((n) => n.type === "image" || (n.type === "paragraph" && paragraphText(n) !== ""));
}

function walk(node: DocNode, fn: (n: DocNode) => boolean): boolean {
  if (fn(node)) return true;
  for (const c of node.content ?? []) {
    if (walk(c, fn)) return true;
  }
  return false;
}

// 按 pid 改草稿里的图片节点属性；找不到（节点已删）返回 false。
export function patchImageAttrs(doc: Doc, pid: number, attrs: Record<string, unknown>): boolean {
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
