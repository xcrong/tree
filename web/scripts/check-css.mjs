#!/usr/bin/env node
// check-css — DESIGN_SYSTEM.md §6/§8 校验口径固化进 lint（零依赖，只读：styles.css / styles/ 下 tokens.css、reset.css、vendor.css、comments.css、settings.css、gitview.css、mobile.css、files.css / src 下 ts(x)）。
//
// 分级取舍（写明在此，改分级先改这里）：
// - 未定义 --tree-* 变量引用 = ERROR（exit 1）。引用可静态穷举：CSS 的 var(--tree-*)、
//   tsx 里的 var(--tree-*) 字符串与 cssVar("--tree-*") 名引用；定义 = tokens.css/styles.css
//   /styles/*.css 的 --tree-* 声明 + tsx 运行时内联写入（对象键 / setProperty）。fallback 不豁免未定义——
//   --tree-accent-soft 事故（真名 -bg）正是靠 fallback 静默兜底才长期没被发现。
// - 裸 hex 颜色（tokens.css 之外）= ERROR（exit 1）。mask-image 行豁免：遮罩渐变里的 #000 只当不透明
//   alpha 用，不是主题色（tokens.css 是唯一色值定义处，DESIGN_SYSTEM §8）。
// - !important = WARN（exit 0）。prefers-reduced-motion 块内的不算（无障碍关动效兜底），块外的
//   一条条列出来：能用层序/特异性解决就别用它（DESIGN_SYSTEM §8）。
// - 类名两个方向 = WARN（exit 0，不阻断）。方向 A「CSS 定义但全仓无引用」与方向 B「tsx 引用
//   但 CSS 无定义」。类名有模板拼接（px-b${}、status-${}）与外部库自加类（TipTap/xterm），
//   静态判定必然有假阳/假阴，硬门禁只会逼出豁免通胀；变量方向假阳性近零，才适合硬门禁。
//   方向 B 即 SegView done-card/spawn-card 虚标类那类问题——输出警告但不拦构建。
//
// 类名提取口径：
// - 方向 B 只认 className 站点（JSX 属性与 dom.className= 赋值）内可识别的静态类名：
//   引号字面量、模板字面量中被空白完整界定的 token、表达式内的字符串字面量。
//   模板中贴着 ${} 的半截 token 不是类名（如 status-、px-b），只记为动态片段，
//   不进方向 B 名单；方向 A 用它做前缀/后缀抑制（见下）。
// - 方向 A 的「已引用」判定从宽（宁可漏报不可误报刷屏）：className 静态名、
//   全仓任意字符串字面量里出现过的同名 token（含 "dragging" 这类 classList.add、
//   ".ProseMirror" 这类 closest 钩子）、与动态片段精确相等或同前缀/后缀的类，
//   都算已引用。被片段抑制的类单列一节输出，便于人工复核抑制是否过宽。
// - *.test.ts(x) 不计入引用（测试字符串不是 shipped UI 的使用证据）。
// - 外部/动态类用 CLASS_ALLOWLIST 豁免，每条注明理由；真实问题不要往里加。

import { readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const WEB_ROOT = dirname(dirname(fileURLToPath(import.meta.url)));
const SRC = join(WEB_ROOT, "src");
const CSS_PATHS = [
  join(SRC, "styles.css"),
  join(SRC, "styles", "tokens.css"),
  join(SRC, "styles", "reset.css"),
  join(SRC, "styles", "vendor.css"),
  join(SRC, "styles", "comments.css"),
  join(SRC, "styles", "settings.css"),
  join(SRC, "styles", "gitview.css"),
  join(SRC, "styles", "mobile.css"),
  join(SRC, "styles", "files.css"),
];

// 外部库自加 / 运行时拼接、静态扫描注定看不见的类。每条理由必须能指到真实代码。
const CLASS_ALLOWLIST = [
  [/^px-b\d+$/, "PixelTree.phase() 以 `px-b${band}` 拼接（band∈0..4），静态扫描只能见前缀 px-b"],
  [/^tiptap$/, "TipTap EditorContent 根元素自加类（styles.css .tail-input .tiptap），与 ProseMirror 同批由库产生"],
  [/^ProseMirror/, "TipTap 内核自加类（ProseMirror / ProseMirror-selectednode 等），本仓 CSS 只覆盖不产生"],
  [/^is-(editor-)?empty$/, "TipTap Placeholder 扩展自加类（is-empty / is-editor-empty），本仓 CSS 只覆盖不产生，与 ProseMirror 同批由库产生"],
  [/^xterm/, "xterm.js 终端宿主自加类（xterm / xterm-viewport 等），本仓 CSS 只覆盖不产生"],
  [/^katex/, "KaTeX 渲染自加类（katex / katex-display 等），本仓 CSS 只覆盖不产生"],
];

const VAR_NAME = "--tree-[\\w-]+";
const CLASS_TOKEN = /^-?[_a-zA-Z][\w-]*$/;

// 裸 hex 颜色：tokens.css 是唯一色值定义处，其余 CSS 一律禁；mask-image 行豁免（#000 只当不透明 alpha 用，不是主题色）。
const HEX_LINE_ALLOW = /mask-image/;
// !important：只允许出现在 prefers-reduced-motion 的全局关断块里（DESIGN_SYSTEM §8），其余 WARN。
const REDUCED_MOTION = /prefers-reduced-motion/;

function rel(p) {
  return relative(WEB_ROOT, p);
}

function lineStartsOf(text) {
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

function walkTs(dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) out.push(...walkTs(p));
    else if (/\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name)) out.push(p);
  }
  return out;
}

// ---- CSS：注释抹除（保行号与长度）----
function stripCssComments(src) {
  const chars = [...src];
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c) {
        if (src[i] === "\\") i++;
        i++;
      }
      i++;
    } else if (c === "/" && src[i + 1] === "*") {
      chars[i] = " ";
      chars[i + 1] = " ";
      i += 2;
      while (i < src.length && !(src[i] === "*" && src[i + 1] === "/")) {
        if (src[i] !== "\n") chars[i] = " ";
        i++;
      }
      if (i < src.length) {
        chars[i] = " ";
        chars[i + 1] = " ";
        i += 2;
      }
    } else i++;
  }
  return chars.join("");
}

// CSS 类定义：按 { } ; 切分 prelude，只在规则选择器 prelude 里取 .class。
// @media/@supports 等分组与 @keyframes 内部不取类（keyframes 内是百分比/from/to，无类）。
function extractCssClasses(css, starts) {
  const found = new Map(); // name -> line（首次）
  const stack = []; // "rule" | "group" | "skip"
  let buf = "";
  let bufStart = 0;
  const note = (name, idx) => {
    if (!found.has(name)) found.set(name, lineOf(starts, idx));
  };
  for (let i = 0; i < css.length; i++) {
    const c = css[i];
    if (c === "{") {
      const pre = buf;
      const inSkip = stack.includes("skip");
      const t = pre.trim();
      let ctx = "rule";
      let take = false;
      if (/^@(-[\w-]+-)?keyframes\b/i.test(t) || /^@font-face\b/i.test(t) || /^@(page|property|counter-style)\b/i.test(t)) {
        ctx = "skip";
      } else if (t.startsWith("@")) {
        ctx = inSkip ? "skip" : "group";
      } else if (!inSkip) {
        take = true;
      }
      if (take) {
        // 选择器里的引号串（属性选择器值）先抹掉，防 [href*="a.b"] 误中类名
        const noStr = pre.replace(/"[^"\n]*"|'[^'\n]*'/g, (m) => " ".repeat(m.length));
        const re = /\.(-?[_a-zA-Z][\w-]*)/g;
        let m;
        while ((m = re.exec(noStr)) !== null) note(m[1], bufStart + m.index);
      }
      stack.push(ctx);
      buf = "";
      bufStart = i + 1;
    } else if (c === "}") {
      stack.pop();
      buf = "";
      bufStart = i + 1;
    } else if (c === ";") {
      buf = "";
      bufStart = i + 1;
    } else {
      if (buf === "") bufStart = i;
      buf += c;
    }
  }
  return found;
}

// @media (prefers-reduced-motion …) 块的范围：[开括号, 闭括号]。这些块里的 !important 是动效关断（低视力/前庭无障碍兜底），不算越权覆盖。
function reducedMotionRanges(css) {
  const stack = [];
  const open = [];
  const ranges = [];
  let prelude = "";
  const isMotion = (t) => t.startsWith("@media") && REDUCED_MOTION.test(t);
  for (let i = 0; i < css.length; i++) {
    const c = css[i];
    if (c === "{") {
      const t = prelude.trim();
      stack.push(t);
      if (isMotion(t)) {
        const r = [i, -1];
        ranges.push(r);
        open.push(r);
      }
      prelude = "";
    } else if (c === "}") {
      const t = stack.pop();
      if (isMotion(t) && open.length > 0) open.pop()[1] = i;
      prelude = "";
    } else if (c === ";") {
      prelude = "";
    } else {
      prelude += c;
    }
  }
  return ranges.filter(([, end]) => end !== -1);
}

// ---- TS/TSX 轻量扫描：抹注释 + 收字面量与模板片段 ----
// 零依赖手写状态机：字符串/模板/正则/注释互不穿透，模板 ${} 表达式递归处理。
// 启发式：' " / 仅在「值起始位」才进字面量/正则态（JSX 文本里的撇号、引号不误吞后文）。
const STRING_START_PUNCT = new Set('([{;:=<>!&|?+-*%~^,/');
const REGEX_START_PUNCT = new Set('([{;:=<>!&|?+-*%~^,`');
const KEYWORDS = new Set(["return", "typeof", "case", "in", "of", "new", "delete", "void", "yield", "await", "throw", "else", "do", "from"]);

function scanSource(src) {
  const clean = [...src];
  const literals = []; // {kind:'sq'|'dq'|'tpl'|'re', start, end, parts:[{text,dynamicBefore,dynamicAfter}]}
  // frame: {t:'code', brace, tplExpr} | {t:'sq'|'dq'} | {t:'tpl', parts, seg, dynamicBefore} | {t:'re', inClass} | {t:'lc'|'bc'}
  const stack = [{ t: "code", brace: 0, tplExpr: false }];
  let i = 0;
  let lastChar = ""; // 最近的非空白标点（词未结束时不更新）
  let lastWord = "";
  let wordBuf = "";
  let lastWasWord = false;

  const top = () => stack[stack.length - 1];
  const blank = (idx) => {
    if (clean[idx] !== "\n") clean[idx] = " ";
  };
  const flushWord = () => {
    if (wordBuf) {
      lastWord = wordBuf;
      wordBuf = "";
    }
  };
  const valueStartOK = (punctSet) => {
    if (lastWasWord) return KEYWORDS.has(lastWord);
    if (lastChar === "") return true;
    return punctSet.has(lastChar);
  };
  const pushPunct = (c) => {
    flushWord();
    lastWasWord = false;
    lastChar = c;
  };

  function endLiteral(frame, endIdx) {
    literals.push({ kind: frame.t, start: frame.start, end: endIdx, parts: frame.parts || [] });
  }

  while (i < src.length) {
    const frame = top();
    const c = src[i];
    const n1 = src[i + 1] || "";

    if (frame.t === "lc") {
      if (c === "\n") stack.pop();
      else blank(i);
      i++;
      continue;
    }
    if (frame.t === "bc") {
      blank(i);
      if (c === "*" && n1 === "/") {
        blank(i + 1);
        i += 2;
        stack.pop();
      } else i++;
      continue;
    }
    if (frame.t === "sq" || frame.t === "dq") {
      const q = frame.t === "sq" ? "'" : '"';
      if (c === "\\") {
        frame.seg += c + n1;
        i += 2;
        continue;
      }
      if (c === q) {
        frame.parts.push({ text: frame.seg, dynamicBefore: false, dynamicAfter: false });
        endLiteral(frame, i + 1);
        stack.pop();
        lastWasWord = false;
        lastChar = q;
        i++;
        continue;
      }
      if (c === "\n") {
        // 未闭合字符串（多半是 JSX 文本撇号误判）：就地收束，防吞后文
        frame.parts.push({ text: frame.seg, dynamicBefore: false, dynamicAfter: false });
        endLiteral(frame, i);
        stack.pop();
        lastWasWord = false;
        lastChar = q;
        continue;
      }
      frame.seg += c;
      i++;
      continue;
    }
    if (frame.t === "re") {
      if (c === "\\") {
        i += 2;
        continue;
      }
      if (c === "[") frame.inClass = true;
      else if (c === "]") frame.inClass = false;
      else if (c === "/" && !frame.inClass) {
        endLiteral(frame, i + 1);
        stack.pop();
        lastWasWord = false;
        lastChar = "/";
        i++;
        continue;
      } else if (c === "\n") {
        endLiteral(frame, i);
        stack.pop();
        lastWasWord = false;
        lastChar = "/";
        continue;
      }
      i++;
      continue;
    }
    if (frame.t === "tpl") {
      if (c === "\\") {
        frame.seg += c + n1;
        i += 2;
        continue;
      }
      if (c === "`") {
        frame.parts.push({ text: frame.seg, dynamicBefore: frame.dynamicBefore, dynamicAfter: false });
        endLiteral(frame, i + 1);
        stack.pop();
        lastWasWord = false;
        lastChar = "`";
        i++;
        continue;
      }
      if (c === "$" && n1 === "{") {
        frame.parts.push({ text: frame.seg, dynamicBefore: frame.dynamicBefore, dynamicAfter: true });
        frame.seg = "";
        frame.dynamicBefore = true;
        stack.push({ t: "code", brace: 0, tplExpr: true });
        i += 2;
        continue;
      }
      frame.seg += c;
      i++;
      continue;
    }

    // code 帧
    if (c === "/" && n1 === "/") {
      blank(i);
      blank(i + 1);
      flushWord();
      stack.push({ t: "lc" });
      i += 2;
      continue;
    }
    if (c === "/" && n1 === "*") {
      blank(i);
      blank(i + 1);
      flushWord();
      stack.push({ t: "bc" });
      i += 2;
      continue;
    }
    if (c === "'" || c === '"') {
      if (valueStartOK(STRING_START_PUNCT)) {
        stack.push({ t: c === "'" ? "sq" : "dq", start: i, seg: "", parts: [] });
        flushWord();
        lastWasWord = false;
      }
      i++;
      continue;
    }
    if (c === "`") {
      // 标签模板（标识符后）也算模板字面量
      stack.push({ t: "tpl", start: i, seg: "", parts: [], dynamicBefore: false });
      flushWord();
      lastWasWord = false;
      i++;
      continue;
    }
    if (c === "/") {
      if (valueStartOK(REGEX_START_PUNCT)) {
        stack.push({ t: "re", start: i, inClass: false, parts: [] });
        flushWord();
        lastWasWord = false;
      } else {
        pushPunct(c);
      }
      i++;
      continue;
    }
    if (c === "{") {
      frame.brace++;
      pushPunct(c);
      i++;
      continue;
    }
    if (c === "}") {
      if (frame.tplExpr && frame.brace === 0) {
        // 回到模板：新片段 dynamicBefore
        stack.pop();
        const tpl = top();
        if (tpl && tpl.t === "tpl") tpl.dynamicBefore = true;
        lastWasWord = false;
        lastChar = "}";
        i++;
        continue;
      }
      frame.brace = Math.max(0, frame.brace - 1);
      pushPunct(c);
      i++;
      continue;
    }
    if (/[\w$]/.test(c)) {
      wordBuf += c;
      lastWasWord = true;
      i++;
      continue;
    }
    if (/\s/.test(c)) {
      flushWord();
      i++;
      continue;
    }
    pushPunct(c);
    i++;
  }
  return { clean: clean.join(""), literals };
}

// 找从 { 开始的匹配 }（跳过字面量/正则跨度，模板整体算其字面量跨度）。
function matchBrace(code, openIdx, spanByStart) {
  let depth = 0;
  let i = openIdx;
  while (i < code.length) {
    const jump = spanByStart.get(i);
    if (jump !== undefined && i !== openIdx) {
      i = jump;
      continue;
    }
    const c = code[i];
    if (c === "{") depth++;
    else if (c === "}") {
      depth--;
      if (depth === 0) return i;
    }
    i++;
  }
  return code.length;
}

// 模板片段 → 完整 token 与动态片段（贴 ${} 且无空白界定的首/末 token 为片段）
function templateTokens(lit, complete, fragments) {
  for (const part of lit.parts) {
    const toks = part.text.split(/\s+/).filter(Boolean);
    toks.forEach((tok, ti) => {
      const isFirst = ti === 0;
      const isLast = ti === toks.length - 1;
      const touchesStart = isFirst && part.dynamicBefore && !/^\s/.test(part.text);
      const touchesEnd = isLast && part.dynamicAfter && !/\s$/.test(part.text);
      if (touchesStart || touchesEnd) {
        fragments.push({ text: tok, kind: touchesStart && touchesEnd ? "both" : touchesStart ? "suf" : "pre" });
      } else {
        complete.push(tok);
      }
    });
  }
}

function plainTokens(lit) {
  const text = lit.parts.map((p) => p.text).join("");
  return text.split(/\s+/).filter(Boolean);
}

// className 表达式里紧贴 ==/===/!=/!== 的字面量是比较操作数（"running"），不是类名。
function isComparisonOperand(code, lit) {
  let j = lit.start - 1;
  while (j >= 0 && /\s/.test(code[j])) j--;
  if (j >= 0 && /(?:===|!==|==|!=)$/.test(code.slice(Math.max(0, j - 2), j + 1))) return true;
  let k = lit.end;
  while (k < code.length && /\s/.test(code[k])) k++;
  const after = code.slice(k, k + 3);
  return after.startsWith("===") || after.startsWith("!==") || after.startsWith("==") || after.startsWith("!=");
}

function allowlisted(name) {
  return CLASS_ALLOWLIST.some(([re]) => re.test(name));
}

function main() {
  const errors = []; // {name, file, line}
  const definedVars = new Map(); // name -> "file:line"
  const runtimeVars = new Map();
  const cssClasses = new Map(); // name -> "file:line"
  const literalClasses = new Map(); // name -> "file:line"（方向 B 静态名）
  const tier2Tokens = new Set(); // 全仓字面量里出现过的 token（方向 A 从宽判定）
  const preFrags = new Set();
  const sufFrags = new Set();
  const rawHex = []; // 裸 hex 颜色（tokens.css 之外）
  const bangImportant = []; // reduced-motion 块外的 !important
  let varRefCount = 0;

  const varRefRe = new RegExp(`var\\(\\s*(${VAR_NAME})`, "g");

  // ---- CSS 侧 ----
  for (const cssPath of CSS_PATHS) {
    const raw = readFileSync(cssPath, "utf8");
    const css = stripCssComments(raw);
    const starts = lineStartsOf(css);
    const file = rel(cssPath);
    const defRe = new RegExp(`(${VAR_NAME})\\s*:`, "g");
    let m;
    while ((m = defRe.exec(css)) !== null) {
      if (!definedVars.has(m[1])) definedVars.set(m[1], `${file}:${lineOf(starts, m.index)}`);
    }
    varRefRe.lastIndex = 0;
    while ((m = varRefRe.exec(css)) !== null) {
      varRefCount++;
      errors.push({ name: m[1], file, line: lineOf(starts, m.index) });
    }
    for (const [name, line] of extractCssClasses(css, starts)) {
      if (!cssClasses.has(name)) cssClasses.set(name, `${file}:${line}`);
    }
    if (!file.endsWith("styles/tokens.css")) {
      const hexLines = css.split("\n");
      const hexRe = /#[0-9a-fA-F]{3,8}\b/g;
      let hm;
      while ((hm = hexRe.exec(css)) !== null) {
        const line = lineOf(starts, hm.index);
        if (!HEX_LINE_ALLOW.test(hexLines[line - 1] ?? "")) rawHex.push(`${file}:${line} ${hm[0]}`);
      }
    }
    {
      const ranges = reducedMotionRanges(css);
      const bangRe = /!\s*important/g;
      let bm;
      while ((bm = bangRe.exec(css)) !== null) {
        if (ranges.some(([a, b]) => bm.index >= a && bm.index <= b)) continue;
        bangImportant.push(`${file}:${lineOf(starts, bm.index)}`);
      }
    }
  }

  // ---- TS/TSX 侧 ----
  for (const filePath of walkTs(SRC)) {
    const raw = readFileSync(filePath, "utf8");
    const file = rel(filePath);
    const { clean, literals } = scanSource(raw);
    const starts = lineStartsOf(clean);
    const loc = (idx) => `${file}:${lineOf(starts, idx)}`;

    // 字面量跨度表（className 表达式括号匹配与站点定位用）
    const spanByStart = new Map();
    for (const lit of literals) {
      const prev = spanByStart.get(lit.start);
      if (prev === undefined || lit.end > prev) spanByStart.set(lit.start, lit.end);
    }

    // 运行时内联定义：对象键 "--tree-x": 与 setProperty("--tree-x", ...)
    const defStarts = new Set();
    const keyRe = new RegExp(`["'](${VAR_NAME})["']\\s*:`, "g");
    let m;
    while ((m = keyRe.exec(clean)) !== null) {
      // 对象键必须前置 { 或 ,（排除三元分支 "--tree-x" : … 被误判为定义）
      let j = m.index - 1;
      while (j >= 0 && /\s/.test(clean[j])) j--;
      if (clean[j] !== "{" && clean[j] !== ",") continue;
      defStarts.add(m.index);
      if (!runtimeVars.has(m[1])) runtimeVars.set(m[1], loc(m.index));
    }
    const spRe = new RegExp(`setProperty\\(\\s*["'](${VAR_NAME})["']`, "g");
    while ((m = spRe.exec(clean)) !== null) {
      const q = clean.indexOf(m[1], m.index);
      defStarts.add(q - 1);
      if (!runtimeVars.has(m[1])) runtimeVars.set(m[1], loc(m.index));
    }

    // var(--tree-*) 引用（含字符串里的 "var(--tree-x)"）
    varRefRe.lastIndex = 0;
    while ((m = varRefRe.exec(clean)) !== null) {
      varRefCount++;
      errors.push({ name: m[1], file, line: lineOf(starts, m.index) });
    }
    // cssVar("--tree-x") 等按名引用：字符串内容恰为变量名的字面量（除定义键外）
    for (const lit of literals) {
      if (lit.kind === "re" || defStarts.has(lit.start)) continue;
      const text = lit.parts.map((p) => p.text).join("");
      const partial = lit.parts.some((p) => p.dynamicBefore || p.dynamicAfter);
      if (!partial && new RegExp(`^${VAR_NAME}$`).test(text)) {
        varRefCount++;
        errors.push({ name: text, file, line: lineOf(starts, lit.start) });
      }
    }

    // 动态片段（全局收集，供方向 A 前缀/后缀抑制；px-b${} 即出自非 className 站点）
    const fileFrags = [];
    for (const lit of literals) {
      if (lit.kind !== "tpl") continue;
      templateTokens(lit, [], fileFrags);
    }
    for (const f of fileFrags) {
      if (f.text.length < 2) continue;
      if (f.kind === "pre" || f.kind === "both") preFrags.add(f.text);
      if (f.kind === "suf" || f.kind === "both") sufFrags.add(f.text);
      tier2Tokens.add(f.text);
    }

    // tier2：任意字面量里的类名形状 token（classList.add("dragging")、".ProseMirror" 等也算引用）
    for (const lit of literals) {
      if (lit.kind === "re") continue;
      const text = lit.parts.map((p) => p.text).join(" ");
      for (const tok of text.split(/[^_a-zA-Z0-9-]+/)) {
        if (tok) tier2Tokens.add(tok.replace(/^\./, ""));
      }
    }

    // className 站点 → 方向 B 静态类名
    const siteRe = /\bclassName\s*=(?!=)/g;
    while ((m = siteRe.exec(clean)) !== null) {
      let p = m.index + m[0].length;
      while (p < clean.length && /\s/.test(clean[p])) p++;
      const ch = clean[p];
      const note = (tok) => {
        if (CLASS_TOKEN.test(tok) && !literalClasses.has(tok)) literalClasses.set(tok, loc(p));
      };
      if (ch === '"' || ch === "'") {
        const lit = literals.find((l) => l.start === p);
        if (lit) for (const tok of plainTokens(lit)) note(tok);
      } else if (ch === "{") {
        const end = matchBrace(clean, p, spanByStart);
        for (const lit of literals) {
          if (lit.kind === "re" || lit.start <= p || lit.start >= end) continue;
          if (isComparisonOperand(clean, lit)) continue;
          if (lit.kind === "tpl") {
            const complete = [];
            templateTokens(lit, complete, []);
            for (const tok of complete) note(tok);
          } else {
            for (const tok of plainTokens(lit)) note(tok);
          }
        }
      }
    }
  }

  // ---- 变量差集（ERROR） ----
  const allDefined = new Set([...definedVars.keys(), ...runtimeVars.keys()]);
  const undefinedRefs = errors.filter((r) => !allDefined.has(r.name));
  const byName = new Map();
  for (const r of undefinedRefs) {
    if (!byName.has(r.name)) byName.set(r.name, []);
    byName.get(r.name).push(`${r.file}:${r.line}`);
  }

  console.log(
    `check-css: --tree-* 定义 ${definedVars.size} 个（CSS）+ ${runtimeVars.size} 个运行时内联，引用 ${varRefCount} 处`,
  );
  if (runtimeVars.size > 0) {
    console.log(`check-css: 运行时内联定义（tsx 对象键/setProperty）: ${[...runtimeVars.keys()].sort().join(", ")}`);
  }
  if (byName.size === 0) {
    console.log("check-css: 未定义变量引用 0 处 — §6 差集为空");
  } else {
    console.log(`check-css: 未定义变量引用 ${undefinedRefs.length} 处（fallback 不豁免）：`);
    for (const name of [...byName.keys()].sort()) {
      console.log(`  ERROR var(${name}) 未定义 → ${byName.get(name).join(", ")}`);
    }
  }

  // ---- 类名方向 A：CSS 定义但无引用（WARN） ----
  const fragExactUsed = (name) =>
    tier2Tokens.has(name) || preFrags.has(name) || sufFrags.has(name);
  const fragPrefixUsed = (name) =>
    [...preFrags].some((f) => f.length >= 3 && name.startsWith(f)) ||
    [...sufFrags].some((f) => f.length >= 3 && name.endsWith(f));

  const unused = [];
  const suppressed = [];
  const allowHitA = [];
  for (const [name, where] of [...cssClasses.entries()].sort(([a], [b]) => (a < b ? -1 : 1))) {
    if (allowlisted(name)) allowHitA.push(name);
    else if (literalClasses.has(name) || tier2Tokens.has(name)) continue;
    else if (fragExactUsed(name) || fragPrefixUsed(name)) suppressed.push(name);
    else unused.push(`${name}（定义于 ${where}）`);
  }

  // ---- 类名方向 B：tsx 引用但 CSS 无定义（WARN） ----
  const unstyled = [];
  const allowHitB = [];
  for (const [name, where] of [...literalClasses.entries()].sort(([a], [b]) => (a < b ? -1 : 1))) {
    if (cssClasses.has(name)) continue;
    if (allowlisted(name)) allowHitB.push(name);
    else unstyled.push(`${name}（引用见 ${where}）`);
  }

  console.log(`check-css: CSS 类 ${cssClasses.size} 个，tsx 静态引用类 ${literalClasses.size} 个`);
  console.log(`check-css: [WARN] CSS 定义但全仓无引用 ${unused.length} 个:`);
  for (const u of unused) console.log(`  WARN ${u}`);
  if (suppressed.length > 0) {
    console.log(`check-css: 动态拼接可能引用（片段前缀/后缀已抑制）${suppressed.length} 个: ${suppressed.join(", ")}`);
  }
  if (allowHitA.length > 0) console.log(`check-css: 允许清单豁免链到（CSS 定义侧）: ${allowHitA.join(", ")}`);
  console.log(`check-css: [WARN] tsx 引用但 CSS 无定义 ${unstyled.length} 个:`);
  for (const u of unstyled) console.log(`  WARN ${u}`);
  if (allowHitB.length > 0) console.log(`check-css: 允许清单豁免链到（tsx 引用侧）: ${allowHitB.join(", ")}`);

  console.log(`check-css: 裸 hex 颜色（tokens.css 之外，mask-image 行豁免）${rawHex.length} 处:`);
  for (const h of rawHex) console.log(`  ERROR ${h}`);
  console.log(`check-css: [WARN] !important（reduced-motion 块外）${bangImportant.length} 处:`);
  for (const b of bangImportant) console.log(`  WARN ${b}`);

  if (byName.size > 0 || rawHex.length > 0) process.exit(1);
}

try {
  main();
} catch (err) {
  console.error(`check-css: 失败 — ${err instanceof Error ? err.message : String(err)}`);
  process.exit(1);
}
