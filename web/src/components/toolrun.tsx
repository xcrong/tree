import { useEffect, useState } from "react";
import { Icon } from "./icons";
import { attachmentUrl } from "../api/client";
import { log } from "../log";
import { ZoomableImage } from "./ImageLightbox";
import { HighlightedTokens, useHighlightedLines } from "./HighlightedCode";
import { languageOfPath } from "./codeLanguage";
import { useT } from "../i18n";
import { ui } from "./primitives";
import { stream } from "./streamClasses";

// toolrun：一次工具调用回合（Delta 式 `Ran N commands ›`）。
// 纯 React 组件，不再依赖 BlockNote 的 createReactBlockSpec。
// assistant 消息里的 toolcall + 紧随其后的 tool 消息按 ToolID 配对后传入。

export interface ToolItem {
  name: string;
  args: string;
  output: string;
  isErr: boolean;
  // toolcall 所在 assistant 消息的落盘时间；没有时间章时由卡片挂载时刻兜底。
  startedAt?: string;
  // 无结果待回填（流式中/跨段未达）：虚线边框 + 「待结果」徽章，与失败态互斥。
  pending?: boolean;
  // toolresult 图片附件引用（Name=attID, Args=mime）；仅图片工具结果携带。
  attId?: string;
  mime?: string;
}

const formatElapsed = (seconds: number): string => {
  const total = Math.max(0, Math.floor(seconds));
  const s = total % 60;
  const minutes = Math.floor(total / 60);
  const m = minutes % 60;
  const h = Math.floor(minutes / 60);
  const pad = (n: number) => String(n).padStart(2, "0");
  return h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
};

export function ToolRunView({ summary, items, threadId }: { summary: string; items: ToolItem[]; threadId?: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const failed = items.some((it) => it.isErr);
  return (
    <div className={`${stream.toolrun}${failed ? ` ${stream.failed}` : ""}`}>
      <button
        className={stream.toolrunHead}
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={open ? t("折叠工具输出") : t("展开工具输出")}
      >
        <span className={stream.toolrunChev}><Icon name={open ? "chevron-down" : "chevron-right"} size={12} /></span>
        <span className={stream.toolrunSummary}>{summary || "tools"}</span>
        <span className={`${ui.badge} ${ui.isNeutral} ${stream.toolrunCount}`}>{items.length}</span>
      </button>
      {open && (
        <div className={stream.toolrunBody}>
          {items.map((it, i) => (
            <ToolItemView key={i} it={it} threadId={threadId} defaultOpen={items.length === 1 || it.isErr} />
          ))}
        </div>
      )}
    </div>
  );
}

// 组内单条：目录式二级折叠，默认收起（单条组直接展开看输出）。
// edit 成功输出形如 `Successfully replaced N block(s) in <path>.\nDiff:\n<display diff>\nPatch:\n<unified patch>`，
// 内联只渲染 Diff 段（+行号/-行号/上下文/省略标记），解析不出则回退纯文本。
export type EditDiffRow = {
  kind: "head" | "hunk" | "add" | "del" | "ctx" | "plain";
  text: string;
};

export function parseEditDiff(output: string): EditDiffRow[] | null {
  const src = output ?? "";
  if (!src.trim()) return null;
  const lines = src.split("\n");
  if (lines.length > 0 && lines[lines.length - 1] === "") lines.pop();
  const diffStart = lines.indexOf("Diff:");
  if (diffStart === -1) return null;
  let diffEnd = lines.length;
  for (let i = diffStart + 1; i < lines.length; i++) {
    if (lines[i] === "Patch:" || lines[i].startsWith("First changed line: ")) {
      diffEnd = i;
      break;
    }
  }
  const diffLines = lines.slice(diffStart + 1, diffEnd);
  let hasDiff = false;
  const rows: EditDiffRow[] = [];
  for (const line of diffLines) {
    const num = /^([+-]| )(\d+) (.*)$/.exec(line);
    if (num) {
      hasDiff = true;
      const kind = num[1] === "+" ? "add" : num[1] === "-" ? "del" : "ctx";
      rows.push({ kind, text: num[3] });
      continue;
    }
    if (/^ +\.{3}$/.test(line) || /^ *\.\.\.$/.test(line)) {
      hasDiff = true;
      rows.push({ kind: "hunk", text: "..." });
      continue;
    }
    if (line.startsWith("@@")) {
      hasDiff = true;
      rows.push({ kind: "hunk", text: line });
      continue;
    }
    rows.push({ kind: "plain", text: line });
  }
  if (!hasDiff) return null;
  const head = lines[0];
  if (head && head.startsWith("Successfully replaced ")) {
    rows.unshift({ kind: "head", text: head });
  }
  return rows;
}

// diff 两侧的着色输入：add/ctx 行按序拼成新文件侧、del/ctx 行按序拼成旧文件侧，各自整段 tokenize——
// 多行字符串/注释/JSX 的语法状态要跨行才连贯，两侧交错拼或逐行单独 tokenize 都会串色。
// at 与 rows 对齐，渲染时按它把 token 行回填给原 diff 行（ctx 行两侧同文，取新侧）。
export type EditDiffCode = {
  readonly next: string;
  readonly prev: string;
  readonly at: readonly ({ readonly side: "next" | "prev"; readonly line: number } | null)[];
};

export function editDiffCode(rows: readonly EditDiffRow[]): EditDiffCode {
  const next: string[] = [];
  const prev: string[] = [];
  const at: ({ side: "next" | "prev"; line: number } | null)[] = [];
  for (const r of rows) {
    if (r.kind === "add" || r.kind === "ctx") {
      at.push({ side: "next", line: next.length });
      next.push(r.text);
      if (r.kind === "ctx") prev.push(r.text);
    } else if (r.kind === "del") {
      at.push({ side: "prev", line: prev.length });
      prev.push(r.text);
    } else {
      at.push(null);
    }
  }
  return { next: next.join("\n"), prev: prev.join("\n"), at };
}

// 行类型 → diff 行样式；kind 只此六种，查表代替一串 if。
const diffRowClass: Record<EditDiffRow["kind"], string> = {
  head: stream.diffHead,
  hunk: stream.diffHunk,
  add: stream.diffAdd,
  del: stream.diffDel,
  ctx: stream.diffCtx,
  plain: stream.diffPlain,
};

function EditDiffView({ output, language }: { output: string; language: string | undefined }) {
  const t = useT();
  const rows = parseEditDiff(output);
  const code = rows === null ? null : editDiffCode(rows);
  // hook 必须无条件调用，故排在 rows 判空之前。
  const nextLines = useHighlightedLines(code?.next ?? "", language);
  const prevLines = useHighlightedLines(code?.prev ?? "", language);
  if (rows === null || code === null) return <pre className={stream.terminalOut} tabIndex={0} role="region" aria-label={t("终端输出")}>{output || "(empty)"}</pre>;
  return (
    <div className={stream.diff} tabIndex={0} role="region" aria-label={t("代码差异")}>
      {rows.map((r, i) => {
        const at = code.at[i];
        const tokens = at === null ? undefined : (at.side === "next" ? nextLines : prevLines)?.[at.line];
        return (
          <div key={i} className={diffRowClass[r.kind]}>
            {tokens === undefined || tokens.length === 0 ? r.text || " " : <HighlightedTokens tokens={tokens} />}
          </div>
        );
      })}
    </div>
  );
}

// 工具 args 展示口径（头部摘要 + 展开全量）：原始 args 一律是 JSON，截断贴出来难读，
// 展开再整贴又与 output 重复（edit 的 diff、read 的路径）。故按工具取主键做人话摘要，
// 展开全量只在「头部未显全、且 output 里没有」时补原文（如 exec 长命令、edit/write 失败）。
function parseToolArgs(args: string): Record<string, unknown> | null {
  try {
    const v: unknown = JSON.parse(args || "");
    if (v && typeof v === "object" && !Array.isArray(v)) return v as Record<string, unknown>;
  } catch (e) {
    log.debug("toolrun.args_parse_failed", "工具参数解析失败（流式半截为预期），回退原始文本", e);
    // 流式半截 args：解析不出，调用方回退原始截断文本。
  }
  return null;
}

const collapseWs = (s: string) => s.replace(/\s+/g, " ").trim();
const strField = (a: Record<string, unknown>, k: string) => {
  const v = a[k];
  return typeof v === "string" ? v.trim() : "";
};
const numField = (a: Record<string, unknown>, k: string) => {
  const v = a[k];
  return typeof v === "number" && Number.isFinite(v) ? String(v) : "";
};
const rawPreviewOf = (args: string) => collapseWs(args || "").slice(0, 80);
// exec 命令原文：正式名 cmd 优先，模型串写的别名（command/code/script…，后端已归一执行）
// 同样要能显在标题上，否则执行成功了头部却空白。cmd 数组按串行顺序拼。
const execCmdField = (a: Record<string, unknown>) => {
  for (const k of ["cmd", "command", "code", "script", "shell_command", "shellCommand", "command_line", "commands", "cmds"]) {
    const v = a[k];
    if (typeof v === "string" && v.trim()) return v;
    if (Array.isArray(v)) {
      const parts = v.filter((x): x is string => typeof x === "string" && x.trim() !== "");
      if (parts.length > 0) return parts.join("\n");
    }
  }
  return "";
};

// 文件类工具（read/write/edit）的目标路径：代码高亮语言按后缀推要用，edit 流式半截 args 的头部摘要也复用。
// args.path 优先；edit args 半截解析不出时退回成功首行「in <path>.」的拼写。
function toolFilePath(it: ToolItem): string {
  const a = parseToolArgs(it.args);
  const p = a ? strField(a, "path") : "";
  if (p) return p;
  if (it.name !== "edit") return "";
  const m = /^Successfully replaced \d+ block\(s\) in (.+)\.$/.exec((it.output || "").split("\n")[0]?.trim() ?? "");
  return m ? m[1] : "";
}

// 模型写的 description 一句话意图（args 首字段）：文档流优先显它，历史/MCP 调用没有则空串。
// codemode 顶层漏写时（模型常只给嵌套调用写）回退取代码里第一个嵌套 description，
// 标题仍是人话而非代码片段；顶层写了恒以顶层为准。
export function toolDescription(it: ToolItem): string {
  const a = parseToolArgs(it.args);
  const top = a ? collapseWs(strField(a, "description")).slice(0, 80) : "";
  if (top || it.name !== "codemode") return top;
  const code = codemodeCode(it);
  return code ? codemodeNestedDescription(code) : "";
}

// 代码里第一个嵌套工具调用的 description 字面量（tools.* / api( 调用附近才认，
// 防把普通字符串里的 description: 当意图）；解析不出回空串，标题回退代码摘要。
function codemodeNestedDescription(code: string): string {
  const re = /description\s*:\s*("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`)/g;
  for (const m of code.matchAll(re)) {
    const before = code.slice(Math.max(0, m.index - 200), m.index);
    if (!/tools\.[A-Za-z0-9_]+\s*\(/.test(before) && !/api\s*\(/.test(before)) continue;
    const lit = m[1];
    let text = lit.slice(1, -1);
    if (lit.startsWith('"')) {
      try {
        text = JSON.parse(lit) as string;
      } catch (e) {
        log.debug("toolrun.nested_desc_parse_failed", "嵌套 description 字面量解析失败，回退原文", e);
      }
    } else {
      text = text.replace(/\\(.)/g, "$1");
    }
    const desc = collapseWs(text).slice(0, 80);
    if (desc) return desc;
  }
  return "";
}

// 头部摘要：description 人话在前，主键细节缀在后面（展开仍可看全量参数/输出）。
export function toolHeaderPreview(it: ToolItem): string {
  const desc = toolDescription(it);
  const detail = toolHeaderDetail(it);
  if (desc && detail && detail !== desc) return `${desc} · ${detail}`;
  return desc || detail;
}

function toolHeaderDetail(it: ToolItem): string {
  const a = parseToolArgs(it.args);
  if (!a) {
    if (it.name === "codemode") {
      const code = codemodeCode(it);
      if (!code) return "js";
      const ops = codemodeOpsOf(code);
      const first = codemodeFirstLineOf(code);
      // 有 description 人话时细节只留内层工具名，不再缀代码首行。
      if (ops.length > 0 && first && !toolDescription(it)) return `${ops.join("+")} · ${first}`;
      if (ops.length > 0) return ops.join("+");
      return first || "js";
    }
    if (it.name === "edit") {
      // 流式半截 args：从已到达的 pi 成功首行取命中拼写。
      const p = toolFilePath(it);
      if (p) return p;
    }
    return rawPreviewOf(it.args);
  }
  switch (it.name) {
    case "read": {
      const parts = [strField(a, "path")];
      const off = numField(a, "offset");
      if (off) parts.push(`offset=${off}`);
      const lim = numField(a, "limit");
      if (lim) parts.push(`limit=${lim}`);
      return parts.filter(Boolean).join(" ");
    }
    case "ls":
    case "write":
    case "edit":
      return strField(a, "path");
    case "grep": {
      const parts = [strField(a, "pattern")];
      const p = strField(a, "path");
      if (p) parts.push(`in ${p}`);
      const lim = numField(a, "limit");
      if (lim) parts.push(`limit=${lim}`);
      const ctx = numField(a, "context");
      if (ctx) parts.push(`context=${ctx}`);
      const glob = strField(a, "glob");
      if (glob) parts.push(`glob=${glob}`);
      return parts.filter(Boolean).join(" ");
    }
    case "find": {
      const parts = [strField(a, "pattern")];
      const p = strField(a, "path");
      if (p) parts.push(`in ${p}`);
      const lim = numField(a, "limit");
      if (lim) parts.push(`limit=${lim}`);
      return parts.filter(Boolean).join(" ");
    }
    case "exec": {
      const cmd = collapseWs(execCmdField(a)).slice(0, 80);
      const cwd = strField(a, "cwd") || strField(a, "workdir") || strField(a, "working_directory");
      return cwd ? `${cmd} (in ${cwd})` : cmd;
    }
    case "spawn": {
      const title = strField(a, "title");
      if (title) {
        const kind = strField(a, "kind");
        return kind ? `${title} (${kind})` : title;
      }
      return collapseWs(strField(a, "task"));
    }
    case "codemode": {
      // {code} 包裹无主键可直显，头部给内层调用名单 + 首行，拒绝贴原始 JSON。
      const code = codemodeCode(it) ?? "";
      if (!code.trim()) return "js";
      const ops = codemodeOpsOf(code);
      const first = codemodeFirstLineOf(code);
      // 有 description 人话时细节只留内层工具名，不再缀代码首行。
      if (ops.length > 0 && first && !toolDescription(it)) return `${ops.join("+")} · ${first}`;
      if (ops.length > 0) return ops.join("+");
      return first || `${code.split("\n").length} lines js`;
    }
    default:
      return rawPreviewOf(it.args);
  }
}

// 展开后在 output 之上补的全量文本（".cmd-args-full" 内容），null=不补：头部已显全、
// 或 output 已含该信息时不再重复贴 args。
export function toolFullArgsText(it: ToolItem): string | null {
  const a = parseToolArgs(it.args);
  const raw = it.args || "";
  if (!a) {
    if (it.name === "codemode") return null;
    if (it.name === "edit") return parseEditDiff(it.output) ? null : raw || null;
    return collapseWs(raw).length >= 80 ? raw : null;
  }
  switch (it.name) {
    case "read":
    case "ls":
    case "grep":
    case "find": {
      // 头部已含全部在场字段；仅主键超长被头部截断时补原文主键。
      const primary = it.name === "grep" || it.name === "find" ? strField(a, "pattern") : strField(a, "path");
      return primary.length > 80 ? primary : null;
    }
    case "edit":
      return parseEditDiff(it.output) ? null : raw || null;
    case "write":
      // 成功时正文直接渲染 content（见 writeContent）；失败只有报错，贴全 args 便于排查。
      return it.isErr ? raw || null : null;
    case "exec": {
      const cmd = execCmdField(a);
      return cmd && (collapseWs(cmd).length > 80 || cmd.includes("\n")) ? cmd : null;
    }
    case "spawn": {
      const task = strField(a, "task");
      if (!task) return null;
      return strField(a, "title") || collapseWs(task).length > 80 || task.includes("\n") ? task : null;
    }
    case "codemode":
      // code 走 CodemodeView 专区渲染，此处不再贴 JSON 防重复。
      return null;
    default:
      return collapseWs(raw).length >= 80 ? raw : null;
  }
}

// spawn 派发指令原文：Master 写给该 SubThread 的 task，供 created 卡展开区看全文；
// 解析不出/无 task 回 null（不渲染展开控件），流式半截 args 不在此出现（卡只在结果配对后渲染）。
export function spawnTaskText(args: string): string | null {
  const a = parseToolArgs(args);
  if (!a) return null;
  const t = strField(a, "task");
  return t ? t : null;
}

// write 成功正文：output 只有 `Successfully wrote to <path>`（头部路径已够），正文改渲染 args.content 原文，
// 不把多行内容塞进转义 JSON；失败仍走 output 报错 + 全 args（toolFullArgsText）。
export function writeContent(it: ToolItem): string | null {
  if (it.name !== "write" || it.isErr) return null;
  const a = parseToolArgs(it.args);
  if (!a || typeof a.content !== "string") return null;
  return a.content;
}

// codemode 正文：args 只是 {code} 包裹，展开必须看 code 原文而非转义 JSON，
// 与 writeContent 同理抽 helper 供头部与正文共用；流式半截 JSON 解析不出时做正则兜底。
function codemodeCode(it: ToolItem): string | null {
  if (it.name !== "codemode") return null;
  const a = parseToolArgs(it.args);
  if (a) {
    // 后端归一的别名（script/js/snippet）同样是正文，正式名 code 优先。
    for (const k of ["code", "script", "js", "javascript", "snippet", "source"]) {
      const code = a[k];
      if (typeof code === "string" && code.trim()) return code;
    }
    return null;
  }
  const m = /"(?:code|script|js)"\s*:\s*"([\s\S]*)/.exec(it.args || "");
  if (!m) return null;
  let frag = m[1].trim();
  // 截断在半个转义处时先收尾，避免 unescape 丢字符；完整包才去末尾引号。
  frag = frag.replace(/,\s*}\s*$|\}\s*$/, "").replace(/"\s*$/, "");
  try {
    return JSON.parse(`"${frag}"`);
  } catch (e) {
    log.debug("toolrun.code_frag_parse_failed", "codemode 代码片段解析失败，回退手工反转义", e);
    return frag
      .replace(/\\n/g, "\n")
      .replace(/\\t/g, "\t")
      .replace(/\\"/g, '"')
      .replace(/\\\\/g, "\\");
  }
}

// 内层调用名单：只看 tools.* 与 api("name")，store/load/text/exit 是编排噪音不收。
const codemodeOpsOf = (code: string): string[] => {
  const ops: string[] = [];
  const seen = new Set<string>();
  const push = (op: string) => {
    const name = op.trim();
    if (!name || seen.has(name)) return;
    seen.add(name);
    ops.push(name);
  };
  for (const m of code.matchAll(/tools\.([A-Za-z0-9_]+)\b/g)) push(m[1]);
  for (const m of code.matchAll(/api\(\s*["']([^"']+)["']/g)) push(m[1]);
  for (const m of code.matchAll(/api\(\s*\{\s*tool\s*:\s*["']([^"']+)["']/g)) push(m[1]);
  return ops.slice(0, 4);
};

// 首个有信息行：跳空行/注释/纯括号，头部才有可读性。
const codemodeFirstLineOf = (code: string): string => {
  for (const line of code.split("\n")) {
    const t = line.trim();
    if (!t || t.startsWith("//") || t.startsWith("/*") || t.startsWith("*") || /^[{}();,]+$/.test(t)) continue;
    return collapseWs(t).slice(0, 60);
  }
  return "";
};

// 工具结果里的代码正文（read 输出 / write 正文 / codemode 代码）：与围栏代码块同一套着色，
// 语言由调用方给（路径后缀推或固定 js）。未就绪/失败/语言未知时就是原文，(empty) 兜底不变。
function CodePre({ code, language, className, label }: { code: string; language?: string; className: string; label: string }) {
  const lines = useHighlightedLines(code, language);
  return (
    <pre className={className} tabIndex={0} role="region" aria-label={label}>
      {lines === undefined
        ? code || "(empty)"
        : lines.map((line, i) => (
            <span key={i}>
              <HighlightedTokens tokens={line} />
              {i === lines.length - 1 ? null : "\n"}
            </span>
          ))}
    </pre>
  );
}

function CodemodeView({ code, output }: { code: string | null; output: string }) {
  const t = useT();
  return (
    <>
      {code !== null && code !== "" && (
        <div className={stream.codemodeCodeWrap}>
          <div className={stream.codemodeLabel}>js</div>
          <CodePre code={code} language="js" className={stream.codemodeCode} label={t("代码")} />
        </div>
      )}
      <CodePre code={output} className={stream.terminalOut} label={t("终端输出")} />
    </>
  );
};

export function ToolItemView({ it, defaultOpen, threadId }: { it: ToolItem; defaultOpen: boolean; threadId?: string }) {
  const t = useT();
  const [open, setOpen] = useState(defaultOpen);
  // 用落盘时间而非首帧时间，刷新页面后计时仍接近工具真实等待时长；旧数据无时间章时才从挂载计。
  const [startedAt] = useState(() => {
    const parsed = it.startedAt ? Date.parse(it.startedAt) : NaN;
    return Number.isFinite(parsed) ? parsed : Date.now();
  });
  const [pendingSeconds, setPendingSeconds] = useState(0);
  useEffect(() => {
    if (!it.pending) return;
    const tick = () => setPendingSeconds(Math.max(0, Math.floor((Date.now() - startedAt) / 1000)));
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [it.pending, startedAt]);
  // 失败首次到达即展开一次：结果回填把 isErr 翻成 true 时命中，用户手动收起后不再反复弹开。
  // 渲染期调整（React「props 变化时调整 state」式）：不在 effect 里同步 setState，省一次级联渲染。
  const [errSeen, setErrSeen] = useState(false);
  if (it.isErr !== errSeen) {
    setErrSeen(it.isErr);
    if (it.isErr) setOpen(true);
  }
  const argPreview = toolHeaderPreview(it);
  const fullArgsText = toolFullArgsText(it);
  const content = writeContent(it);
  const code = it.name === "codemode" ? codemodeCode(it) : null;
  // 失败输出是报错文案不是代码，不猜语言（走纯文本）；非文件工具 toolFilePath 返回空串，同样留白。
  const language = it.isErr ? undefined : languageOfPath(toolFilePath(it));
  return (
    <div className={`${stream.terminal}${it.isErr ? ` ${stream.err}` : it.pending ? ` ${stream.pending}` : ""}`}>
      <button
        className={`${stream.terminalCmd} ${stream.terminalToggle}`}
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={open ? t("折叠该条输出") : t("展开该条输出")}
      >
        <span className={stream.toolrunChev}><Icon name={open ? "chevron-down" : "chevron-right"} size={12} /></span>
        <span className={stream.prompt}>$</span>
        <span className={stream.cmdName}>{it.name}</span>
        {it.isErr && <span className={`${ui.badge} ${ui.isBadgeDanger} ${stream.toolFailedLabel}`}>{t("失败")}</span>}
        {!it.isErr && it.pending && (
          <span
            className={`${ui.badge} ${ui.isNeutral} ${stream.toolPendingLabel}`}
            title={t("等待工具结果，已运行 {elapsed}", { elapsed: formatElapsed(pendingSeconds) })}
          >
            {t("待结果 · {elapsed}", { elapsed: formatElapsed(pendingSeconds) })}
          </span>
        )}
        {argPreview && <code className={stream.cmdArgs}>{argPreview}</code>}
      </button>
      {open && (
        <>
          {fullArgsText && (
            <div className={stream.terminalCmd}>
              <code className={`${stream.cmdArgs} ${stream.cmdArgsFull}`}>{fullArgsText}</code>
            </div>
          )}
          {it.name === "codemode" ? (
            <CodemodeView code={code} output={it.output} />
          ) : it.name === "edit" ? (
            <EditDiffView output={it.output} language={language} />
          ) : content !== null ? (
            <CodePre code={content} language={language} className={stream.terminalOut} label={t("终端输出")} />
          ) : (
            <>
              <CodePre code={it.output} language={language} className={stream.terminalOut} label={t("终端输出")} />
              {it.attId && threadId && (
                <div className={`${stream.userImages} ${stream.toolImage}`}>
                  <ZoomableImage className={stream.userThumb} src={attachmentUrl(threadId, it.attId)} alt={it.mime || it.attId} loading="lazy" />
                </div>
              )}
            </>
          )}
        </>
      )}
    </div>
  );
}
