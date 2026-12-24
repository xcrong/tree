// user 文本围栏切分（纯逻辑）：历史侧渲染直出代码块、尾输入框召回时还原成
// 段落+代码块节点共用同一份口径，免得两边对围栏闭合的理解漂移。

function splitParas(text: string): string[] {
  return text
    .split(/\n{2,}/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// user 文本分片：围栏代码块单独直出，其余仍按段走引用块（保持纯文本口径，不渲染 markdown）。
// 围栏认 ``` 起头行（语言标注可选），闭合按 CommonMark 口径：整行只有反引号且个数 ≥ 开启围栏。
// 闭合必须比长短——若只认「正好 3 个」，内容里一行 ``` 会把 ```` 围栏提前闭合，后半段裸奔成正文。
export type UserPart = { t: "text"; text: string } | { t: "code"; text: string };

export function backtickRun(line: string): number {
  const trimmed = line.trim();
  const run = /^`+/.exec(trimmed)?.[0].length ?? 0;
  return run === trimmed.length ? run : 0;
}

export function splitUserParts(text: string): UserPart[] {
  const lines = text.split("\n");
  const parts: UserPart[] = [];
  let buf: string[] = [];
  let code: string[] | null = null;
  let fenceLen = 0;
  const flushText = () => {
    const t = buf.join("\n");
    buf = [];
    for (const p of splitParas(t)) parts.push({ t: "text", text: p });
  };
  const flushCode = () => {
    if (code) {
      const t = code.join("\n");
      if (t.trim()) parts.push({ t: "code", text: t });
    }
    code = null;
    fenceLen = 0;
  };
  for (const line of lines) {
    if (code) {
      if (backtickRun(line) >= fenceLen) flushCode();
      else code.push(line);
      continue;
    }
    const head = line.trimStart();
    if (head.startsWith("```")) {
      flushText();
      code = [];
      fenceLen = /^`+/.exec(head)?.[0].length ?? 3;
      continue;
    }
    buf.push(line);
  }
  if (code) flushCode();
  else flushText();
  return parts;
}

// 行内语法解析（纯逻辑）：只认 tailDrafts.inlineText() 产出的这套行内标记，
// 块级 markdown（#、-、>、表格、分隔线）一律按字面文本，故不复用 react-markdown。
export type InlineNode =
  | { t: "text"; text: string }
  | { t: "strong"; children: InlineNode[] }
  | { t: "em"; children: InlineNode[] }
  | { t: "strike"; children: InlineNode[] }
  | { t: "code"; text: string }
  | { t: "link"; href: string; children: InlineNode[] };

const WS = /\s/u;
const PUNCT = /[\p{P}\p{S}]/u;
const ALNUM = /[\p{L}\p{N}]/u;

function charBefore(s: string, i: number): string | undefined {
  if (i <= 0) return undefined;
  const prev = s.charCodeAt(i - 1);
  if (prev >= 0xdc00 && prev <= 0xdfff && i >= 2) {
    const hi = s.charCodeAt(i - 2);
    if (hi >= 0xd800 && hi <= 0xdbff) return s.slice(i - 2, i);
  }
  return s[i - 1];
}

function charAfter(s: string, i: number): string | undefined {
  if (i >= s.length) return undefined;
  const c = s.charCodeAt(i);
  if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) return s.slice(i, i + 2);
  return s[i];
}

const isWS = (c?: string): boolean => c === undefined || WS.test(c);
const isPunct = (c?: string): boolean => c !== undefined && PUNCT.test(c);
const isAlnum = (c?: string): boolean => c !== undefined && ALNUM.test(c);

// CommonMark 定界符侧规则：串首/串尾按空白侧处理；单星号夹在字母数字之间不开不合，
// 免得 a*b*c、2*3*4 被误判成强调。
function leftFlanking(s: string, i: number, len: number): boolean {
  const before = charBefore(s, i);
  const after = charAfter(s, i + len);
  return !isWS(after) && (!isPunct(after) || isWS(before) || isPunct(before));
}

function rightFlanking(s: string, i: number, len: number): boolean {
  const before = charBefore(s, i);
  const after = charAfter(s, i + len);
  return !isWS(before) && (!isPunct(before) || isWS(after) || isPunct(after));
}

function canOpenEm(s: string, i: number, len: number): boolean {
  if (!leftFlanking(s, i, len)) return false;
  return !(len === 1 && rightFlanking(s, i, len) && isAlnum(charBefore(s, i)));
}

function canCloseEm(s: string, i: number, len: number): boolean {
  if (!rightFlanking(s, i, len)) return false;
  return !(len === 1 && leftFlanking(s, i, len) && isAlnum(charAfter(s, i + len)));
}

function runLen(s: string, i: number, end: number, ch: string): number {
  let j = i;
  while (j < end && s[j] === ch) j++;
  return j - i;
}

// 行内代码闭合游程必须与开启游程等长；找不到配对就整段按字面保留。
function findCodeClose(s: string, from: number, end: number, run: number): number {
  let i = from;
  while (i < end) {
    if (s[i] === "`") {
      const len = runLen(s, i, end, "`");
      if (len === run) return i;
      i += len;
      continue;
    }
    i++;
  }
  return -1;
}

// 代码段内的定界符不参与配对；strike 只认 inlineText 产出的 ~~。
type CloseRun = { index: number; len: number; match: number };

function findEmphasisClose(
  s: string,
  from: number,
  end: number,
  ch: "*" | "~",
  openLen: number,
): CloseRun | null {
  let i = from;
  while (i < end) {
    if (s[i] === "`") {
      const run = runLen(s, i, end, "`");
      const close = findCodeClose(s, i + run, end, run);
      i = close === -1 ? i + run : close + run;
      continue;
    }
    if (s[i] === ch) {
      const len = runLen(s, i, end, ch);
      // 闭合只吃掉本次用得上的那几个（match），余下的留在流里继续解析：
      // 序列化把「删除线跨粗体词」「粗体跨斜体词」写成相邻游程（~~a~~~~**b**~~、**a*****b*****c**），
      // 整段吞掉闭合游程会把后一段的开启定界符一并吃掉，正文露出字面星号/波浪号。
      const ok = ch === "~" ? len >= 2 && rightFlanking(s, i, 2) : canCloseEm(s, i, len);
      if (ok) return { index: i, len, match: ch === "~" ? 2 : Math.min(openLen, len) };
      // 波浪号按每对计，失败也逐位后移（游程里下一对仍可能闭合）；星号整个游程同开口径。
      i += ch === "~" ? 1 : len;
      continue;
    }
    i++;
  }
  return null;
}

// 只放行安全 scheme（及无 scheme 的相对地址）；javascript: 等退化为纯文本，
// 数值/命名实体编码的冒号先解码再判，防 href 属性被浏览器解码成危险协议。
function safeHref(href: string): boolean {
  const decoded = href.replace(/&#(?:0*58|0*x0*3a);?|&colon;?/gi, ":");
  const m = /^([a-zA-Z][a-zA-Z0-9+.-]*):/.exec(decoded);
  if (!m) return true;
  return /^(?:https?|mailto|tel)$/i.test(m[1]);
}

type LinkMatch = { labelEnd: number; end: number; href: string; unsafe: boolean };

function tryLink(s: string, start: number, end: number): LinkMatch | null {
  let i = start + 1;
  let depth = 1;
  while (i < end) {
    if (s[i] === "`") {
      const run = runLen(s, i, end, "`");
      const close = findCodeClose(s, i + run, end, run);
      if (close !== -1) {
        i = close + run;
        continue;
      }
      i += run;
      continue;
    }
    if (s[i] === "[") depth++;
    else if (s[i] === "]") {
      depth--;
      if (depth === 0) break;
    }
    i++;
  }
  const labelEnd = i;
  if (depth !== 0 || s[labelEnd + 1] !== "(") return null;
  let j = labelEnd + 2;
  let paren = 0;
  let href = "";
  while (j < end) {
    const c = s[j];
    if (c === ")") {
      if (paren === 0) break;
      paren--;
      href += c;
    } else if (c === "(") {
      if (paren >= 1) return null;
      paren++;
      href += c;
    } else if (WS.test(c) || c === "[" || c === "]") return null;
    else href += c;
    j++;
  }
  if (j >= end || paren !== 0 || href === "") return null;
  return { labelEnd, end: j + 1, href, unsafe: !safeHref(href) };
}

function pushText(out: InlineNode[], t: string): void {
  if (t === "") return;
  const last = out[out.length - 1];
  if (last && last.t === "text") last.text += t;
  else out.push({ t: "text", text: t });
}

function parseRange(s: string, start: number, end: number, allowLinks: boolean): InlineNode[] {
  const out: InlineNode[] = [];
  let plain = "";
  const flush = () => {
    pushText(out, plain);
    plain = "";
  };
  let i = start;
  while (i < end) {
    const c = s[i];
    if (c === "`") {
      const run = runLen(s, i, end, "`");
      const close = findCodeClose(s, i + run, end, run);
      if (close !== -1) {
        let inner = s.slice(i + run, close);
        // CommonMark：两端各有一个空格且内容不全为空白时剥掉一对空格。
        if (inner.length >= 2 && inner[0] === " " && inner[inner.length - 1] === " " && inner.trim() !== "") {
          inner = inner.slice(1, -1);
        }
        flush();
        out.push({ t: "code", text: inner });
        i = close + run;
        continue;
      }
      plain += "`".repeat(run);
      i += run;
      continue;
    }
    if (c === "[" && allowLinks) {
      const link = tryLink(s, i, end);
      if (link) {
        flush();
        if (link.unsafe) pushText(out, s.slice(i, link.end));
        else out.push({ t: "link", href: link.href, children: parseRange(s, i + 1, link.labelEnd, false) });
        i = link.end;
        continue;
      }
      plain += "[";
      i++;
      continue;
    }
    if (c === "*" || c === "~") {
      const run = runLen(s, i, end, c);
      const opener = c === "~" ? run === 2 && leftFlanking(s, i, run) : canOpenEm(s, i, run);
      if (opener) {
        const close = findEmphasisClose(s, i + run, end, c, c === "~" ? 2 : run);
        if (close) {
          flush();
          pushText(out, c.repeat(run - close.match));
          const inner = parseRange(s, i + run, close.index, true);
          let wrapped = inner;
          if (c === "~") wrapped = [{ t: "strike", children: inner }];
          else {
            if (close.match >= 2) wrapped = [{ t: "strong", children: wrapped }];
            if (close.match % 2 === 1) wrapped = [{ t: "em", children: wrapped }];
          }
          out.push(...wrapped);
          i = close.index + close.match;
          continue;
        }
      }
      plain += c.repeat(run);
      i += run;
      continue;
    }
    plain += c;
    i++;
  }
  flush();
  return out;
}

export function parseUserInline(text: string): InlineNode[] {
  return parseRange(text, 0, text.length, true);
}
