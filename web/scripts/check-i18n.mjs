#!/usr/bin/env bun
// check-i18n — 前端 i18n 覆盖门禁：
// 1) 每个 t("静态原文") 的 key 必须在 i18n/en 合并字典里有译文（缺 = ERROR，英文界面会回落中文）；
// 2) 同 key 在不同域字典里译文必须一致（冲突 = ERROR）；
// 3) 字典里没被任何 t() 用到的键 = WARN（冗余，不阻断）。
// 扫描口径：先按词法剥注释（认字符串/模板/正则字面量，保留换行），再整文件匹配独立标识符 t(...)
// 的静态字面量第一参（"…" / '…' / 无反引号插值的 `…`，允许跨行）；member 调用 obj.t(...) 不算。
// 动态拼 key 本来就违反 i18n 规范，不会被统计。用法：cd web && bun scripts/check-i18n.mjs。
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(fileURLToPath(new URL(".", import.meta.url)), "..");
const srcRoot = join(webRoot, "src");
const dictDir = join(srcRoot, "i18n", "en");
const domains = readdirSync(dictDir)
  .filter((n) => n.endsWith(".ts"))
  .map((n) => n.slice(0, -3))
  .sort();

const merged = {};
const owner = {};
const conflicts = [];
for (const d of domains) {
  const mod = await import(join(dictDir, `${d}.ts`));
  const dict = mod.default ?? {};
  for (const [k, v] of Object.entries(dict)) {
    if (k in merged && merged[k] !== v) {
      conflicts.push(`${owner[k]}: ${JSON.stringify(merged[k])}\n${d}: ${JSON.stringify(v)}\n键: ${k}`);
    }
    merged[k] = v;
    owner[k] = d;
  }
}

const skipDir = join("src", "i18n", "en");
const files = [];
(function walk(dir) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) walk(p);
    else if (/\.(ts|tsx)$/.test(name) && !name.includes(".test.") && !p.includes(skipDir)) files.push(p);
  }
})(srcRoot);

// 词法级剥注释：字符串/模板/正则字面量原样保留，注释字符换成空格、换行保留（行号不漂）。
// 正则起点用「前一个非空白字符」启发式判断（操作符/分隔符之后才算正则，否则按除号）。
function stripComments(src) {
  const out = [];
  let i = 0;
  const n = src.length;
  let prevSig = "";
  const push = (ch) => {
    out.push(ch);
    if (ch !== " " && ch !== "\t" && ch !== "\r" && ch !== "\n") prevSig = ch;
  };
  while (i < n) {
    const c = src[i];
    const d = src[i + 1];
    if (c === "/" && d === "/") {
      while (i < n && src[i] !== "\n") {
        out.push(" ");
        i++;
      }
      continue;
    }
    if (c === "/" && d === "*") {
      out.push(" ", " ");
      i += 2;
      while (i < n && !(src[i] === "*" && src[i + 1] === "/")) {
        out.push(src[i] === "\n" ? "\n" : " ");
        i++;
      }
      if (i < n) {
        out.push(" ", " ");
        i += 2;
      }
      continue;
    }
    if (c === "/" && (prevSig === "" || "(,=:[!&|?{};+-*%~^<>".includes(prevSig))) {
      // 正则字面量：原样抄到未转义的 /（含字符类 [...]）；遇换行未闭合则退化为普通除号。
      let j = i + 1;
      let inClass = false;
      let closed = false;
      while (j < n && src[j] !== "\n") {
        if (src[j] === "\\") {
          j += 2;
          continue;
        }
        if (src[j] === "[") inClass = true;
        else if (src[j] === "]") inClass = false;
        else if (src[j] === "/" && !inClass) {
          closed = true;
          break;
        }
        j++;
      }
      if (closed) {
        for (let k = i; k <= j; k++) push(src[k]);
        i = j + 1;
        continue;
      }
    }
    if (c === '"' || c === "'" || c === "`") {
      push(c);
      i++;
      while (i < n) {
        const ch = src[i];
        push(ch);
        if (ch === "\\") {
          i++;
          if (i < n) {
            push(src[i]);
            i++;
          }
          continue;
        }
        i++;
        if (ch === c) break;
      }
      continue;
    }
    push(c);
    i++;
  }
  return out.join("");
}

function lineStarts(text) {
  const starts = [0];
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") starts.push(i + 1);
  return starts;
}

function lineOf(starts, idx) {
  let lo = 0;
  let hi = starts.length - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (starts[mid] <= idx) lo = mid;
    else hi = mid - 1;
  }
  return lo + 1;
}

const callRe = /(?<![\w$.])t\(\s*(?:"((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'|`((?:[^`\\$]|\\.)*)`)/g;
function decode(kind, body) {
  if (kind === 0) {
    try {
      return JSON.parse(`"${body}"`);
    } catch {
      return body;
    }
  }
  return body.replace(/\\(.)/g, (_, c) => ({ n: "\n", t: "\t", r: "\r", "\\": "\\", '"': '"', "'": "'", "`": "`" })[c] ?? c);
}

const used = new Map(); // key -> Set("file:line")
for (const f of files) {
  const text = stripComments(readFileSync(f, "utf8"));
  const starts = lineStarts(text);
  callRe.lastIndex = 0;
  let m;
  while ((m = callRe.exec(text)) !== null) {
    let key;
    if (m[1] !== undefined) key = decode(0, m[1]);
    else if (m[2] !== undefined) key = decode(1, m[2]);
    else key = decode(2, m[3]);
    if (/^[\x20-\x7e]*$/.test(key)) continue; // 纯 ASCII 文案（品牌名等）不需要译文
    const at = `${relative(webRoot, f)}:${lineOf(starts, m.index)}`;
    if (!used.has(key)) used.set(key, new Set());
    used.get(key).add(at);
  }
}

const missing = [...used.entries()].filter(([k]) => !(k in merged));
const unused = Object.keys(merged).filter((k) => !used.has(k));

for (const [k, ats] of missing) {
  console.log(`缺译文: ${JSON.stringify(k)}\n  用于 ${[...ats].join(", ")}`);
}
for (const c of conflicts) console.log(`译文冲突:\n  ${c.replace(/\n/g, "\n  ")}`);
if (unused.length > 0) {
  console.log(`未使用的字典键 ${unused.length} 条: ${unused.slice(0, 20).map((k) => JSON.stringify(k)).join(", ")}${unused.length > 20 ? " …" : ""}`);
}

console.log(`i18n: ${used.size} 个调用键，${Object.keys(merged).length} 条字典，缺译文 ${missing.length}，冲突 ${conflicts.length}`);
if (missing.length > 0 || conflicts.length > 0) process.exit(1);
