#!/usr/bin/env node
// check-storage — 前端本地存储限定门禁（AGENTS §2：localStorage 只许存本机视图偏好，
// 影响「什么需要我处理」的判定或需跨端一致的业务状态一律以后端为真相，落盘后端经 SSE 同步）。
//
// 机械能拦的是「绕过统一底座直连存储」：
// - 全仓只有白名单文件允许直接触碰 localStorage/sessionStorage 标识符；
// - 其余文件必须经 utils/appStorage.ts 的 readString/writeString/readJson/removeString 底座
//   （底座自带 try/catch + 日志，并让「存了哪些键」集中在一处可审计）。
// 白名单每条附理由；真实业务需要直连时先讨论，别往白名单加。
//
// 扫描口径：剥注释（同 check-i18n 的状态机），匹配独立标识符 localStorage/sessionStorage
// （含 globalThis.localStorage / window.sessionStorage 这类成员访问）。*.test.* 是测试
// 夹具，不拦。白名单只按仓库相对路径匹配。
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const SRC = join(fileURLToPath(new URL(".", import.meta.url)), "..", "src");

// 允许直连存储的文件（相对 web/ 的路径），每条理由必须能指到真实代码。
const ALLOW = new Map([
  ["src/utils/appStorage.ts", "统一读写底座：getItem/setItem 带 try/catch + 日志，其余模块一律经此"],
  ["src/log.ts", "日志阈值 tree.logLevel：在 appStorage 之前加载的独立小工具，读失败静默走缺省"],
  ["src/utils/webBuild.ts", "一次性自愈刷新标记用 sessionStorage（10s 冷却防 reload 循环），非业务状态"],
]);

// 同 check-i18n 的词法级剥注释：字符串/模板/正则原样保留，注释换空白保行号。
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

function walk(dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) out.push(...walk(p));
    else if (/\.(ts|tsx)$/.test(name) && !/\.test\.tsx?$/.test(name)) out.push(p);
  }
  return out;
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

// 独立标识符（排除对象属性 .localStorage 与声明同名变量后的局部引用场景暂不豁免）：
// (?<![\w$.]) 保证 .localStorage 属于全局对象访问时也照样拦，这里只排除更长的标识符前缀。
const STORAGE_RE = /(?<![\w$])(localStorage|sessionStorage)(?![\w$])/g;

const errors = [];
for (const filePath of walk(SRC)) {
  const rel = relative(join(SRC, ".."), filePath);
  const allowed = ALLOW.has(rel);
  const text = stripComments(readFileSync(filePath, "utf8"));
  const starts = lineStarts(text);
  STORAGE_RE.lastIndex = 0;
  let m;
  while ((m = STORAGE_RE.exec(text)) !== null) {
    if (allowed) break;
    errors.push(`${rel}:${lineOf(starts, m.index)} 直连 ${m[1]}`);
  }
}

if (errors.length > 0) {
  console.error("check-storage: 只允许在统一底座/明确白名单里直接访问 localStorage/sessionStorage：");
  for (const e of errors) console.error("  ERROR " + e);
  console.error("  请改用 utils/appStorage.ts 的 readString/writeString（AGENTS §2：localStorage 只存本机视图偏好）");
  process.exit(1);
}
console.log("check-storage: localStorage/sessionStorage 直连 0 处 — 全仓走 appStorage 底座");
