// 工作区相对路径（及用户家目录 / 临时目录下的绝对路径）的保守判定：
// 从行内 code / 用户消息 @提及 中认出可点开的路径 chip。
// 纯函数，不碰后端与 UI；放行条件宁严勿松，避免把普通标识符/URL/系统路径误做成坏链接。

export interface WorkspacePathLink {
  path: string;
  line?: number;
  /** 行号范围后缀 `path:start-end` 的 end（含）；单行或无行号时无。 */
  endLine?: number;
}

const PATH_EXTS = new Set([
  "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "mts", "cts", "json", "jsonc", "md", "markdown",
  "css", "scss", "less", "html", "htm", "yml", "yaml", "toml", "ini", "txt", "sh", "bash", "zsh",
  "py", "rs", "c", "h", "cc", "cpp", "hpp", "java", "kt", "rb", "php", "lua", "swift", "sql",
  "xml", "svg", "vue", "svelte", "lock", "env", "png", "jpg", "jpeg", "gif", "webp", "bmp", "ico",
]);

// 绝对路径只收用户家目录与临时目录的常见前缀（系统路径 /etc /usr /bin 之类不成 chip）；
// 后端还会按真实家目录与临时目录再校一次（越界回 denied，chip 同样退化成普通 code）。
const ABS_PATH_PREFIXES = [
  "/Users/", "/home/", "/root/",
  "/tmp/", "/private/tmp/",
  "/var/folders/", "/private/var/folders/",
];

function isAllowedAbsPath(path: string): boolean {
  if (path === "/tmp" || path === "/private/tmp") return true;
  return ABS_PATH_PREFIXES.some((prefix) => path.startsWith(prefix));
}

/** 解析行内 code 的内容：合法返回相对/允许的绝对路径与可选行号，否则 null。 */
export function parseWorkspacePath(raw: string): WorkspacePathLink | null {
  const s = raw.trim();
  if (s === "" || /\s/.test(s) || s.includes("://") || s.startsWith("~") || s.startsWith("\\")) {
    return null;
  }
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0) return null;
  }
  let path = s;
  let line: number | undefined;
  let endLine: number | undefined;
  const m = /:(\d+)(?:-(\d+))?$/.exec(s);
  if (m) {
    path = s.slice(0, m.index);
    const start = Number(m[1]);
    if (!Number.isSafeInteger(start) || start < 1) return null;
    line = start;
    if (m[2] !== undefined) {
      const end = Number(m[2]);
      if (!Number.isSafeInteger(end) || end < start) return null;
      endLine = end;
    }
  }
  if (path === "" || path.includes(":") || path.includes("\\") || path.includes("..")) {
    // 含 ":"、"\\" 或 ".." 直接拒（保守：不与路径安全口径纠缠）。
    return null;
  }
  // 只认 ASCII 路径字符：中文斜杠词（读/写）之类不是路径。
  if (!/^[A-Za-z0-9._@+\-/]+$/.test(path)) return null;
  const abs = path.startsWith("/");
  if (abs && !isAllowedAbsPath(path)) return null;
  const segs = (abs ? path.slice(1) : path).split("/");
  if (segs.some((seg) => seg === "" || seg === ".")) return null;
  // 点开头段（隐藏目录/文件）照常算路径（.github/workflows/ci.yml、.husky/pre-push）；
  // 只有整条由「.已知扩展名」拼成的扩展名列表（.html/.svg）仍不是路径。
  if (segs.every((seg) => seg.startsWith(".") && PATH_EXTS.has(seg.slice(1).toLowerCase()))) return null;
  const base = segs[segs.length - 1];
  const dot = base.lastIndexOf(".");
  const ext = dot >= 0 ? base.slice(dot + 1).toLowerCase() : "";
  if (!path.includes("/") && !PATH_EXTS.has(ext)) return null;
  return endLine === undefined ? { path, line } : { path, line, endLine };
}

export type AtPathPart =
  | { t: "text"; text: string }
  | { t: "path"; text: string; link: WorkspacePathLink };

// 用户消息里的 @<path>：只认左侧非字母数字的 @，取至下一个空白；
// 捕获串再走 parseWorkspacePath，故 user@example.com / @todo 保留为普通文本。
export function splitAtPathMentions(text: string): AtPathPart[] {
  const out: AtPathPart[] = [];
  const re = /@([^\s@`*~[\]]+)/gu;
  let cursor = 0;
  for (const m of text.matchAll(re)) {
    const idx = m.index;
    if (idx === undefined) continue;
    const before = idx > 0 ? text.charCodeAt(idx - 1) : -1;
    if (before >= 0 && (isWordChar(before))) continue;
    const link = parseWorkspacePath(m[1]);
    if (!link) continue;
    if (idx > cursor) out.push({ t: "text", text: text.slice(cursor, idx) });
    out.push({ t: "path", text: m[0], link });
    cursor = idx + m[0].length;
  }
  if (cursor < text.length) out.push({ t: "text", text: text.slice(cursor) });
  return out;
}

function isWordChar(code: number): boolean {
  return (code >= 48 && code <= 57) || (code >= 65 && code <= 90) || (code >= 97 && code <= 122) || code === 95;
}
