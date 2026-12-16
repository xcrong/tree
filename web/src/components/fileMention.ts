// @ 文件补全的纯逻辑层：不碰 React/ProseMirror，只把「候选路径 + 已输入 query」
// 算成菜单项与插入文本，过滤/排序规则可脱离编辑器单测（bun test）。

export interface FileItem {
  /** 相对工作区路径（/ 分隔），选中后写进文档的就是它（前面补 @、后面补空格）。 */
  path: string;
  /** 实际插入文本：@路径 + 尾空格，方便紧接着继续打字。 */
  insert: string;
  /** 展示用：文件名（主）+ 目录（次），长路径不至于把一行撑爆。 */
  base: string;
  dir: string;
}

export function formatFileInsert(path: string): string {
  return `@${path} `;
}

// 路径拆两段：最后一段是文件名，前面的目录原样保留（无目录为空串）。
export function splitFilePath(path: string): { base: string; dir: string } {
  const i = path.lastIndexOf("/");
  if (i < 0) return { base: path, dir: "" };
  return { base: path.slice(i + 1), dir: path.slice(0, i) };
}

export function toFileItems(paths: string[]): FileItem[] {
  const seen = new Set<string>();
  const out: FileItem[] = [];
  for (const raw of paths) {
    const path = raw.trim();
    if (path === "" || seen.has(path)) continue;
    seen.add(path);
    const { base, dir } = splitFilePath(path);
    out.push({ path, insert: formatFileInsert(path), base, dir });
  }
  return out;
}

function byLenThenPath(a: string, b: string): number {
  if (a.length !== b.length) return a.length - b.length;
  return a < b ? -1 : a > b ? 1 : 0;
}

// 兜底过滤：后端已按同一规则（大小写不敏感子串、basename 命中优先、短路径在前）过滤，
// 这里复算一遍是为了让「菜单里显示的恒匹配当前 query」不依赖网络回来的时机。
export function filterFileCandidates(files: string[], query: string): string[] {
  const q = query.trim().toLowerCase();
  if (q === "") return [...files];
  const baseHits: string[] = [];
  const pathHits: string[] = [];
  for (const p of files) {
    const lp = p.toLowerCase();
    if (!lp.includes(q)) continue;
    const base = splitFilePath(lp).base;
    (base.includes(q) ? baseHits : pathHits).push(p);
  }
  return [...baseHits.sort(byLenThenPath), ...pathHits.sort(byLenThenPath)];
}

// 菜单项版过滤：保持候选集与顺序与 filterFileCandidates 一致，只是带上 insert/base/dir。
export function filterFileItems(items: FileItem[], query: string): FileItem[] {
  const order = filterFileCandidates(
    items.map((it) => it.path),
    query,
  );
  const byPath = new Map(items.map((it) => [it.path, it]));
  const out: FileItem[] = [];
  for (const p of order) {
    const it = byPath.get(p);
    if (it) out.push(it);
  }
  return out;
}
