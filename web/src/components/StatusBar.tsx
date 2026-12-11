// 统一底栏：全宽沉底，左状态右配置（VSCode 式）。
// 左侧=当前上下文（后端状态圆点 + 模型组合选择 + 底栏容量树），右侧=全局配置（主题图标 + 设置齿轮）。
// 容量树来自 GET /api/threads/{id}/context（App 轮询传入，本组件只展示）；树按钮展开就地小面板，
// 面板上段看上下文构成，下段收累计输入/输出/Hit/缓存率（UsageStats 只搬位置，计算口径不变）。
// 空闲 connected 不占文案只留圆点；running/失败/离线等才显示文字，避免文案跳动.
// 选项全部来自后端 GET /api/providers（每个供应商 × 其有效模型列表，去重合并当前模型置首位；
// 无档案的供应商仅一项“id / （默认）”），文案格式 `provider / model`；
// 当前生效项沿用后端 current 口径（provider 对且 model 对），由 App 传入的 status 回显；
// 离线时下拉仅占位（“—”），不提供可选手感。
// 主题（浅色/深色/跟随系统）：localStorage key tree.theme 持久化，
// document.documentElement.dataset.theme 切换，无值=跟随系统（tokens 的
// prefers-color-scheme 回落块接管，无需 JS 监听）；main.tsx 首屏先调 initTheme 防闪.

import { useEffect, useId, useRef, useState, type ChangeEvent } from "react";
import type { ContextInfo, GitStatusInfo, ProviderInfo, Status, StatusInfo, ThreadUsage } from "../types";
import { profileThinkingOptions, thinkingOptionsForModel } from "../thinking";
import { normalizeUsage } from "../utils/usage";
import { StatusBlock } from "./PixelBlock";
import { log } from "../log";

export type ThemeMode = "light" | "dark" | "system";

export const THEME_KEY = "tree.theme";

export function loadTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(THEME_KEY);
    return raw === "light" || raw === "dark" ? raw : "system";
  } catch (e) {
    log.warn("theme.load_failed", "主题读取失败，按跟随系统处理", e);
    return "system";
  }
}

export function applyTheme(mode: ThemeMode): void {
  const root = document.documentElement;
  if (mode === "light") root.dataset.theme = "light";
  else if (mode === "dark") root.dataset.theme = "dark";
  else delete root.dataset.theme;
}

/** 首屏调用：读缓存即设 dataset，抢在首帧渲染前，避免浅/深闪烁。 */
export function initTheme(): void {
  try {
    applyTheme(loadTheme());
  } catch (e) {
    log.warn("theme.init_failed", "主题初始化失败，保持跟随系统", e);
    // localStorage 不可用时保持跟随系统
  }
}

// 复制文本：优先异步 Clipboard API；非安全上下文（无 navigator.clipboard）回退临时 textarea + execCommand。
async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (e) {
    log.debug("clipboard.api_failed", "Clipboard API 写入失败，回退 execCommand 路径", e);
    // 落到下面的回退路径，不直接报失败
  }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "0";
    ta.style.left = "0";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  } catch (e) {
    log.warn("clipboard.copy_failed", "复制最终失败（含回退路径）", e);
    return false;
  }
}

// 状态栏用量即 Thread 元数据 usage（累计值）：空=未产生用量，展示占位“—”。
export type UsageProp = ThreadUsage | null | undefined;



// 紧凑格式：<1000 原样，k/M 保留 1 位去尾 0（1200→1.2k，2000→2k，23400→23.4k）。
export function formatCompact(n?: number): string {
  if (n == null) return "—";
  if (n < 1000) return `${n}`;
  if (n < 1_000_000) return `${(n / 1000).toFixed(1).replace(/\.0$/, "")}k`;
  return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
}

// 缓存命中率：命中 / 输入总数（后端 InputTokens 已含 Hit，见 providers.Usage 口径），
// 保留 1 位小数去尾 0；分母缺失/为 0 或命中未知返回 null（未知不冒充 0%）。
export function formatCacheRate(cached?: number, input?: number): string | null {
  if (cached == null || input == null || input <= 0) return null;
  const pct = Math.min(100, Math.max(0, (cached / input) * 100));
  return `${pct.toFixed(1).replace(/\.0$/, "")}%`;
}

function ArrowUpIcon() {
  return (
    <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 19V5M5 12l7-7 7 7" />
    </svg>
  );
}

function ArrowDownIcon() {
  return (
    <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 5v14M19 12l-7 7-7-7" />
    </svg>
  );
}

// 推拉托盘箭头（与计数用的 ArrowUp/Down 区分：带底部横线表示落盘/远端）。
function PushIcon() {
  return (
    <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 16V4M6 10l6-6 6 6" />
      <path d="M4 20h16" />
    </svg>
  );
}

function PullIcon() {
  return (
    <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 4v12M6 10l6 6 6-6" />
      <path d="M4 20h16" />
    </svg>
  );
}

export function UsageStats({ usage }: { usage: UsageProp }) {  const { input, output, cached } = normalizeUsage(usage);
  const noData =
    (input == null && output == null && cached == null) ||
    (input === 0 && output === 0 && (cached == null || cached === 0));
  if (noData) {
    return (
      <span className="status-item dim" title="暂无用量">
        —
      </span>
    );
  }
  // 后端 InputTokens 为总数口径（含 Hit，OpenAI 式；Anthropic 已归一），
  // 展示 ↑ 为 fresh = 总数 - Hit（去重，不双算），Hit 另列。
  const hit = cached != null && cached !== 0 ? cached : undefined;
  const fresh = input != null && hit != null && input >= hit ? input - hit : input;
  const showHit = hit != null;
  // 缓存率 = 命中 / 输入总数；命中为 0 时也显示 0%（Hit 量为 0 时隐藏，但比率仍是 0）。
  const cacheRate = formatCacheRate(cached, input);
  const rateText = cacheRate ? ` / 缓存命中率 ${cacheRate}` : "";
  const full =
    showHit && input != null
      ? `输入 ${fresh ?? "—"}（共 ${input}，命中 ${hit} 已排除） / 输出 ${output ?? "—"}${rateText}（累计，存 Thread 元数据）`
      : `输入 ${fresh ?? input ?? "—"} / 输出 ${output ?? "—"}${showHit ? ` / 缓存命中 ${hit}` : ""}${rateText}（累计，存 Thread 元数据）`;
  return (
    <span className="status-item dim usage-stats" title={full} aria-label={full}>
      <span className="usage-item" title={showHit && input != null ? `输入 ${fresh}（共 ${input}，命中 ${hit} 已排除）` : `输入 ${fresh ?? "—"}`}>
        <ArrowUpIcon />
        <span>{formatCompact(fresh)}</span>
      </span>
      <span className="usage-item" title={`输出 ${output ?? "—"}`}>
        <ArrowDownIcon />
        <span>{formatCompact(output)}</span>
      </span>
      {showHit && (
        <span className="usage-item" title={`缓存命中 ${hit}`}>
          <span className="usage-hit">Hit</span>
          <span>{formatCompact(hit)}</span>
        </span>
      )}
      {cacheRate && (
        <span className="usage-item" title={`缓存命中率 ${cacheRate}（命中 ${cached ?? "—"} / 输入共 ${input ?? "—"}）`}>
          <span className="usage-hit">缓存率</span>
          <span>{cacheRate}</span>
        </span>
      )}
    </span>
  );
}

// ---- 底栏上下文容量：一棵 12×12 空心树 + 就地小面板（树与面板同一安全岛） ----
// 构成条只画 system/tools/历史/图片四项，条长按四项之和归一（一眼看占比），
// 精确 token 数放 title；messages 字段后端有，展示层不单列（已含在历史口径里）。
const CTX_PARTS = [
  { key: "system", label: "系统" },
  { key: "tools", label: "工具" },
  { key: "history", label: "历史" },
  { key: "images", label: "图片" },
] as const;

export function ContextPanel({ ctx, usage, id }: { ctx: ContextInfo | null; usage: UsageProp; id?: string }) {
  const used = ctx?.used ?? 0;
  const limit = ctx?.limit ?? 0;
  const threshold = ctx?.threshold ?? 0;
  const known = limit > 0;
  const percent = known ? Math.round((used / limit) * 100) : null;
  // auto-compact 水位：阈值已知才给剩余，透支夹到 0（不让剩余出现负数）。
  const remaining = threshold > 0 ? Math.max(0, threshold - used) : null;
  const parts = CTX_PARTS.map((p) => ({ ...p, value: Math.max(0, ctx?.[p.key] ?? 0) }));
  const total = parts.reduce((sum, p) => sum + p.value, 0);
  return (
    <div id={id} className="ctx-panel" role="group" aria-label="上下文容量详情">
      <div className="ctx-panel-top">
        <div className="ctx-panel-line strong">已用 {formatCompact(used)} / 上限 {known ? formatCompact(limit) : "未知"} · {percent != null ? `${percent}%` : "—"}</div>
        <div className="ctx-panel-line" title={threshold > 0 ? `auto-compact 阈值 ${threshold} tokens` : "auto-compact 阈值未知"}>
          {remaining != null ? `距 auto-compact 还有 ${formatCompact(remaining)}` : "距 auto-compact 阈值未知"}
        </div>
        {!known ? <div className="ctx-panel-line warn">上限未知，按默认估算，不触发压缩保证</div> : null}
        <div className="ctx-bars">
          {parts.map((p) => {
            const share = total > 0 ? Math.round((p.value / total) * 100) : 0;
            const detail = `${p.label} ${p.value} tokens（占构成 ${share}%）`;
            return (
              <div className="ctx-bar-row" key={p.key} title={detail} aria-label={detail}>
                <span className="ctx-bar-label">{p.label}</span>
                <span className="ctx-bar-track"><span className="ctx-bar-fill" style={{ width: `${share}%` }} /></span>
                <span className="ctx-bar-num">{formatCompact(p.value)}</span>
              </div>
            );
          })}
        </div>
      </div>
      <div className="ctx-panel-bottom">
        <div className="ctx-panel-line">累计用量（输入已扣 Hit；存 Thread 元数据）</div>
        <UsageStats usage={usage} />
      </div>
    </div>
  );
}

// 轮廓树造型：16×16 橡树剪影（冠 x3~13 y3~13 / 干 x7~8 y12~14 / 基 x6~9 y14~15 / 地平线 y15）。
// 叶自下而上按 percent 裁剪：clip 只包“填充层”（冠体+光影+树干），轮廓线与地平线常驻，不引新依赖。
const CTX_TREE_CANOPY =
  "M7 3H9V4H10V5H11V6H12V8H13V10H12V11H11V12H10V13H6V12H5V11H4V10H3V8H4V6H5V5H6V4H7Z";
const CTX_TREE_TRUNK_OUTLINE = "M7 12H9V14H10V15H6V14H7Z";

export function ContextTree({ ctx, usage }: { ctx: ContextInfo | null; usage: UsageProp }) {
  const idBase = useId().replace(/[^a-zA-Z0-9_-]/g, "");
  const clipId = `${idBase}-clip`;
  const panelId = `${idBase}-panel`;
  const wrapRef = useRef<HTMLSpanElement | null>(null);
  const enterTimer = useRef<number | undefined>(undefined);
  const leaveTimer = useRef<number | undefined>(undefined);
  const [pinned, setPinned] = useState(false);
  const [preview, setPreview] = useState(false);
  const open = pinned || preview;

  const used = ctx?.used ?? 0;
  const limit = ctx?.limit ?? 0;
  const known = ctx != null && limit > 0 && ctx.used != null;
  const percent = known ? Math.round((used / limit) * 100) : null;
  // 空/未知上限置灰；>70% 黄、>90% 红（色值全走 --tree-status-* token）。
  const level = percent == null ? "unknown" : percent > 90 ? "danger" : percent > 70 ? "warn" : "ok";
  const title =
    ctx == null
      ? "暂无上下文数据"
      : !known
        ? "未知上限仅估算"
        : `上下文 ${used} / ${limit}（${percent ?? "—"}%）${pinned ? " · 已钉住，点击收起" : " · 悬停看构成"}`;

  const clearEnter = () => {
    if (enterTimer.current !== undefined) window.clearTimeout(enterTimer.current);
    enterTimer.current = undefined;
  };
  const clearLeave = () => {
    if (leaveTimer.current !== undefined) window.clearTimeout(leaveTimer.current);
    leaveTimer.current = undefined;
  };
  const close = () => {
    clearEnter();
    clearLeave();
    setPinned(false);
    setPreview(false);
  };

  // 面板打开时挂 Esc / 外面点击收起；树+面板是同一个 ref 容器，点面板内部不算“外面”。
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") close();
    };
    const onDown = (e: MouseEvent) => {
      if (wrapRef.current && e.target instanceof Node && !wrapRef.current.contains(e.target)) close();
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("mousedown", onDown);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("mousedown", onDown);
    };
  }, [open]);

  useEffect(() => () => { clearEnter(); clearLeave(); }, []);

  // hover 300ms 预展；移出 200ms 延时收（钉住态由 pinned 保住），给树→面板之间留移动余量。
  const onEnter = () => {
    clearLeave();
    if (!pinned && enterTimer.current === undefined) {
      enterTimer.current = window.setTimeout(() => { enterTimer.current = undefined; setPreview(true); }, 300);
    }
  };
  const onLeave = () => {
    clearEnter();
    if (leaveTimer.current === undefined) {
      leaveTimer.current = window.setTimeout(() => { leaveTimer.current = undefined; setPreview(false); }, 200);
    }
  };

  const fillPct = percent ?? 0;
  // clip 矩形按 16 格算（viewBox 16×16），地平线 y15 不进 clip，常驻托底。
  const clipY = 16 - (fillPct * 16) / 100;
  const clipH = (fillPct * 16) / 100;
  return (
    <span ref={wrapRef} className="ctx-tree-wrap" onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <button
        type="button"
        className="icon-btn status-icon-btn ctx-tree-btn"
        onClick={() => { clearEnter(); clearLeave(); setPinned((v) => !v); setPreview(false); }}
        onFocus={() => { clearLeave(); setPreview(true); }}
        onBlur={onLeave}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-label={title}
        title={title}
      >
        <span className={`ctx-tree ${level}`} aria-hidden="true">
          <svg viewBox="0 0 16 16" width="14" height="14" className="ctx-tree-svg">
            <defs>
              <clipPath id={clipId}>
                <rect x="0" y={clipY} width="16" height={clipH} />
              </clipPath>
            </defs>
            <g clipPath={`url(#${clipId})`}>
              <path className="ctx-tree-body" d={CTX_TREE_CANOPY} />
              <rect className="ctx-tree-hi" x="5" y="6" width="2" height="1" />
              <rect className="ctx-tree-hi" x="4" y="8" width="1" height="1" />
              <rect className="ctx-tree-lo" x="10" y="9" width="2" height="1" />
              <rect className="ctx-tree-lo" x="9" y="10" width="2" height="1" />
              <rect className="ctx-tree-trunk" x="7" y="12" width="2" height="2" />
              <rect className="ctx-tree-trunk" x="6" y="14" width="4" height="1" />
              <rect className="ctx-tree-trunk-hi" x="7" y="12" width="1" height="2" />
              <rect className="ctx-tree-trunk-lo" x="8" y="12" width="1" height="2" />
            </g>
            <path className="ctx-tree-outline" d={CTX_TREE_CANOPY} />
            <path className="ctx-tree-trunk-outline" d={CTX_TREE_TRUNK_OUTLINE} />
            <rect className="ctx-tree-ground" x="2" y="15" width="12" height="1" />
          </svg>
        </span>
        <span className={`ctx-tree-pct ${level}`}>{percent != null ? `${percent}%` : "—"}</span>
      </button>
      {open ? <ContextPanel id={panelId} ctx={ctx} usage={usage} /> : null}
    </span>
  );
}

// 底栏 git 一眼状态：选中会话 workdir 的分支/hash/前后计数/改动行（后端 GET /api/threads/{id}/git）。
// isGit=false（非仓）直接隐藏；ahead/behind 为 0 不占位；增删行有一侧为 0 只显另一侧。
// 前后计数箭头复用用量段同款 SVG（本文件禁用 unicode 箭头），~/?/+/- 走纯文本 + CSS 取色。
// 推拉按钮按计数显示：无 upstream 推拉无可为，整组隐藏；有可推/可拉才露按钮。
// behind 由后端节流后台 fetch 保新鲜（不 fetch 的本地 refs 会把 pull 藏死）。
// 飞行态仍渲染该按钮：点击瞬间按钮不能消失，禁用/提示要还挂原处。
export function GitStatus({
  git,
  busy,
  notice,
  onGitAction,
  onOpenDiff,
}: {
  git: GitStatusInfo | null | undefined;
  /** 推拉飞行态：非空时两按钮都禁用，正在执行的那个 title 显示 …中。 */
  busy?: "push" | "pull" | null;
  /** 推拉结果短提示：纯展示，消失计时由 App 侧管。 */
  notice?: { ok: boolean; text: string } | null;
  onGitAction?: (kind: "push" | "pull") => void;
  /** 点整段打开工作区改动 Tab（由 App 做 diff 单例聚焦）。 */
  onOpenDiff?: () => void;
}) {
  if (!git || !git.isGit) return null;
  const branch = git.branch ?? "";
  const hash = git.hash ?? "";
  if (!branch && !hash) return null;
  const upstream = git.upstream ?? "";
  const isBusy = !!busy;
  const ahead = git.ahead ?? 0;
  const behind = git.behind ?? 0;
  // 无可推 / 无可拉就不露按钮（跨会话切回来也不会看见一个废按钮）；计数为真值靠后端后台 fetch。
  const showPush = upstream !== "" && (ahead > 0 || busy === "push");
  const showPull = upstream !== "" && (behind > 0 || busy === "pull");
  const pushTitle = busy === "push" ? "推送中…" : `推送 ${branch} 到 ${upstream}`;
  const pullTitle = busy === "pull" ? "拉取中…" : `拉取 ${upstream} 并快进合并（不产生 merge commit）`;
  const staged = git.staged ?? 0;
  const unstaged = git.unstaged ?? 0;
  const untracked = git.untracked ?? 0;
  const ins = git.insertions ?? 0;
  const del = git.deletions ?? 0;
  const modified = staged + unstaged;
  const dirty = !!git.dirty;
  const full =
    `git ${branch}${hash ? ` ${hash}` : ""}` +
    `${ahead > 0 ? `（领先 ${ahead}）` : ""}${behind > 0 ? `（落后 ${behind}）` : ""}` +
    ` · 暂存 ${staged} 未暂存 ${unstaged} 未跟踪 ${untracked} · +${ins} -${del}` +
    `${dirty ? " · 有未提交改动" : " · 干净"}`;
  return (
    <>
      <button
        type="button"
        className="status-item dim git-status"
        title={`查看工作区改动（${full}）`}
        aria-label={`查看工作区改动（${full}）`}
        onClick={() => onOpenDiff?.()}
      >
        <span className={dirty ? "git-branch is-dirty" : "git-branch"} title={dirty ? `${branch}（有未提交改动）` : branch}>
          {branch}
          {dirty ? "*" : ""}
        </span>
        {hash ? (
          <span className="git-hash" title={`commit ${hash}`}>
            {hash}
          </span>
        ) : null}
        {ahead > 0 ? (
          <span className="git-item" title={`领先上游 ${ahead} 个提交`}>
            <ArrowUpIcon />
            <span>{ahead}</span>
          </span>
        ) : null}
        {behind > 0 ? (
          <span className="git-item" title={`落后上游 ${behind} 个提交`}>
            <ArrowDownIcon />
            <span>{behind}</span>
          </span>
        ) : null}
        {modified > 0 ? (
          <span className="git-item" title={`已跟踪改动 ${modified}（暂存 ${staged} + 未暂存 ${unstaged}）`}>
            <span className="git-mod">~{modified}</span>
          </span>
        ) : null}
        {untracked > 0 ? (
          <span className="git-item" title={`未跟踪文件 ${untracked} 个`}>
            <span className="git-untracked">?{untracked}</span>
          </span>
        ) : null}
        {ins > 0 ? (
          <span className="git-item" title={`新增 ${ins} 行`}>
            <span className="git-add">+{ins}</span>
          </span>
        ) : null}
        {del > 0 ? (
          <span className="git-item" title={`删除 ${del} 行`}>
            <span className="git-del">-{del}</span>
          </span>
        ) : null}
      </button>
      {/* 推拉按钮与结果提示放在 git-status 容器之外：该容器 max-width+overflow:hidden 会裁掉尾部按钮。 */}
      {showPush || showPull ? (
        <span className="status-item git-actions">
          {showPush ? (
            <button
              className="icon-btn status-icon-btn git-action"
              onClick={(e) => { e.stopPropagation(); onGitAction?.("push"); }}
              disabled={isBusy}
              title={pushTitle}
              aria-label={pushTitle}
            >
              <PushIcon />
            </button>
          ) : null}
          {showPull ? (
            <button
              className="icon-btn status-icon-btn git-action"
              onClick={(e) => { e.stopPropagation(); onGitAction?.("pull"); }}
              disabled={isBusy}
              title={pullTitle}
              aria-label={pullTitle}
            >
              <PullIcon />
            </button>
          ) : null}
        </span>
      ) : null}
      {notice ? (
        <span className={notice.ok ? "git-notice ok" : "git-notice err"} title={notice.text}>
          {notice.text}
        </span>
      ) : null}
      <span className="status-div" aria-hidden="true">
        |
      </span>
    </>
  );
}

// 组合项 value 编码分隔符（U+001F，providerId 与 model 均不可能包含该字符）。
const SEP = "\u001f";

interface Combo {
  providerId: string;
  // null=默认项（选中后不传 model，守后端配置值）；非空=具体模型。
  model: string | null;
  label: string;
  value: string;
}

// 有效模型列表：当前模型 model 与 modelProfiles[].id 去重合并，model 置首位，空串过滤。
function effectiveModels(p: ProviderInfo): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (m?: string) => {
    if (m && !seen.has(m)) {
      seen.add(m);
      out.push(m);
    }
  };
  push(p.model);
  for (const pr of p.modelProfiles ?? []) push(pr.id);
  return out;
}

export default function StatusBar({
  status,
  usage,
  context,
  git,
  gitBusy,
  gitNotice,
  onGitAction,
  onOpenDiff,
  onChange,
  providers,
  onOpenSettings,
  disabled,
  disabledHint,
  workdir,
  updateDot,
  canStop,
  stopping,
  onStop,
}: {
  status: StatusInfo;
  /** 选中会话累计用量（输入/输出/Hit/缓存率）：不再常驻底栏，只由容量树面板透传给 UsageStats。 */
  usage: UsageProp;
  /** 选中会话上下文容量（App 轮询 GET /api/threads/{id}/context），本组件只展示不拉取。 */
  context?: ContextInfo | null;
  /** 选中会话 workdir 的 git 一眼状态（App 按 selected.id 轮询 GET /api/threads/{id}/git），非仓传 {isGit:false} 即隐藏。 */
  git?: GitStatusInfo | null;
  /** 推拉飞行态（App 侧 gitBusy），透传给 GitStatus 禁用两按钮。 */
  gitBusy?: "push" | "pull" | null;
  /** 推拉结果短提示（App 侧 gitNotice），GitStatus 内纯展示不计时。 */
  gitNotice?: { ok: boolean; text: string } | null;
  /** 推拉按钮回调（App 侧 handleGitAction 调后端 pull/push）。 */
  onGitAction?: (kind: "push" | "pull") => void;
  /** 点底栏 git 状态打开/聚焦工作区改动 Tab（App 侧保证 diff 单例）。 */
  onOpenDiff?: () => void;
  onChange: (s: StatusInfo) => void;
  providers?: ProviderInfo[];
  onOpenSettings: () => void;
  disabled?: boolean;
  disabledHint?: string;
  /** 当前会话工作区路径（选中 Thread 的 workspaces[0].Path），空则不展示。 */
  workdir?: string;
  /** 有新版时在设置齿轮上打小红点（App 启动空闲 fetchVersion 结果）。 */
  updateDot?: boolean;
  /** 选中 Thread/SubThread 为 running 时才为 true，底栏渲染停止键。 */
  canStop?: boolean;
  /** 中断请求飞行中：按钮禁用防重入。 */
  stopping?: boolean;
  /** 调后端 POST /api/threads/{id}/interrupt 中断选中项。 */
  onStop?: () => void;
}) {
  const live = (providers ?? []).length > 0;

  // 组合项：每个供应商 × 其有效模型列表；无模型数据仅一项默认。
  const combos: Combo[] = [];
  for (const p of providers ?? []) {
    const eff = effectiveModels(p);
    if (eff.length === 0) {
      combos.push({
        providerId: p.id,
        model: null,
        label: `${p.id} / （默认）`,
        value: `${p.id}${SEP}`,
      });
    } else {
      for (const m of eff) {
        combos.push({
          providerId: p.id,
          model: m,
          label: `${p.id} / ${m}`,
          value: `${p.id}${SEP}${m}`,
        });
      }
    }
  }
  // 回显兜底：status 指向的组合不在列表里时（如后端新增/旧快照），补一项保证下拉不丢回显。
  if (
    status.provider &&
    !combos.some((c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""))
  ) {
    const m = status.model ?? "";
    combos.push({
      providerId: status.provider,
      model: m || null,
      label: m ? `${status.provider} / ${m}` : `${status.provider} / （默认）`,
      value: `${status.provider}${SEP}${m}`,
    });
  }

  const hit = combos.find(
    (c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""),
  );
  const selectedValue = hit ? hit.value : "";

  const handleSelect = (e: ChangeEvent<HTMLSelectElement>) => {
    const raw = e.target.value;
    if (!raw) return;
    const idx = raw.indexOf(SEP);
    const providerId = idx >= 0 ? raw.slice(0, idx) : raw;
    const model = idx >= 0 ? raw.slice(idx + SEP.length) : "";
    // 默认项 model 为空串：App 侧视为空守后端值，不传 model。
    onChange({ ...status, provider: providerId, model });
  };

  // 思考强度选项：当前模型的档案 ThinkingOptions 优先（第一项即默认，原样透传，仅前置自动），
  // 档案缺失/空档位时回落发现档位（本栏无 details 源，直接回落内置表；表单内有 details 时走 details）。
  const statusProvider = (providers ?? []).find((x) => x.id === status.provider);
  const profOpts = profileThinkingOptions(statusProvider?.modelProfiles, status.model ?? "");
  const thinkingOpts = thinkingOptionsForModel(undefined, status.model ?? "", profOpts);
  // connected 空闲=绿，running/tool/重试=蓝，后端不可达/失败=红，离线=灰。
  const backendText = status.backend || "—";
  const isIdle = backendText === "connected（/api）";
  const dotCls = !live
    ? "off"
    : /不可达|失败|failed|cancelled/i.test(backendText)
      ? "err"
      : /running|tool:|重试|attempt/i.test(backendText)
        ? "busy"
        : "ok";
  // dotCls 四值 → 状态方块七态：ok→succeeded／busy→running／err→failed／off→pending
  // （只做展示映射，不改上面 dotCls 的取值逻辑；状态色/形由 StatusBlock 出）
  const dotStatus = (cls: string): Status =>
    cls === "ok" ? "succeeded" : cls === "busy" ? "running" : cls === "err" ? "failed" : "pending";

  // 工作区路径点击复制：路径常驻不消失，成功/失败在路径旁短显提示，1800ms 后收起。
  // 反馈绑定当时 workdir，切 Thread 后 workdir 变了自动失效，不用 effect 复位。
  const [copyFeedback, setCopyFeedback] = useState<{ forWorkdir: string; ok: boolean } | null>(null);
  const copyTimer = useRef<number | undefined>(undefined);
  const clearCopyTimer = () => {
    if (copyTimer.current !== undefined) window.clearTimeout(copyTimer.current);
    copyTimer.current = undefined;
  };
  useEffect(() => () => clearCopyTimer(), []);
  const handleCopyPath = async () => {
    if (!workdir) return;
    clearCopyTimer();
    const ok = await copyText(workdir);
    setCopyFeedback({ forWorkdir: workdir, ok });
    copyTimer.current = window.setTimeout(() => setCopyFeedback(null), 1800);
  };
  const copyState =
    copyFeedback && copyFeedback.forWorkdir === workdir ? (copyFeedback.ok ? "ok" : "err") : null;

  // 主题三态图标：单图标点击循环 light → dark → system，持久化 + 即时设 dataset。
  const [theme, setTheme] = useState<ThemeMode>(loadTheme);
  useEffect(() => {
    applyTheme(theme);
    try {
      localStorage.setItem(THEME_KEY, theme);
    } catch (e) {
      log.warn("theme.persist_failed", "主题持久化失败，不影响本次切换", e);
      // 持久化失败不影响本次切换
    }
  }, [theme]);

  const themeMeta =
    theme === "light" ? { label: "浅色" } : theme === "dark" ? { label: "深色" } : { label: "跟随系统" };
  const cycleTheme = () => {
    setTheme((t) => (t === "light" ? "dark" : t === "dark" ? "system" : "light"));
  };

  const themeIcon =
    theme === "light" ? (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
        <circle cx="12" cy="12" r="4" />
        <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
      </svg>
    ) : theme === "dark" ? (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
      </svg>
    ) : (
      <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="2" y="3" width="20" height="14" rx="2" />
        <line x1="8" y1="21" x2="16" y2="21" />
        <line x1="12" y1="17" x2="12" y2="21" />
      </svg>
    );

  return (
    <footer className="statusbar">
      <div className="status-left">
        <span className="status-item" title={isIdle ? "后端空闲" : `后端：${backendText}`}>
          <span className={`status-dot ${dotCls}`}>
            <StatusBlock status={dotStatus(dotCls)} />
          </span>
          {!isIdle && <span className="status-item dim">{backendText}</span>}
        </span>
        {canStop ? (
          <button
            className="icon-btn status-icon-btn"
            onClick={onStop}
            disabled={!!stopping}
            title={stopping ? "停止中…" : "停止当前会话"}
            aria-label={stopping ? "停止中" : "停止当前会话"}
          >
            <svg viewBox="0 0 24 24" width="12" height="12" fill="currentColor" aria-hidden="true">
              <rect x="6" y="6" width="12" height="12" />
            </svg>
          </button>
        ) : null}
        {workdir ? (
          <span className="status-path-wrap">
            <button
              type="button"
              className="status-item dim status-path"
              title={copyState === "err" ? "复制失败，点击重试" : `点击复制路径：${workdir}`}
              aria-label={copyState === "err" ? `复制路径失败，点击重试：${workdir}` : `复制路径：${workdir}`}
              onClick={() => void handleCopyPath()}
            >
              {workdir}
            </button>
            {copyState ? (
              <span className={copyState === "ok" ? "status-path-copied ok" : "status-path-copied err"} role="status">
                {copyState === "ok" ? "已复制" : "复制失败，点击重试"}
              </span>
            ) : null}
          </span>
        ) : null}
        <GitStatus git={git} busy={gitBusy} notice={gitNotice} onGitAction={onGitAction} onOpenDiff={onOpenDiff} />
        <ContextTree ctx={context ?? null} usage={usage} />
      </div>
      <div className="status-right">
        <label className="status-item" title={disabled ? (disabledHint || "子会话模型请在设置 Subagents 配") : "供应商 / 模型（主模型，子会话在设置 Subagents 配）"}>
          <select value={selectedValue} onChange={handleSelect} disabled={!live || !!disabled} aria-label="供应商 / 模型">
            {(!live || selectedValue === "") && (
              <option key="" value="">
                —
              </option>
            )}
            {combos.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
        </label>
        <label
          className="status-item"
          title={disabled ? (disabledHint || "子会话思考强度请在设置 Subagents 配") : "思考强度（主会话；子会话在设置 Subagents 配）"}
        >
          <select
            className="status-thinking-select"
            value={status.thinkingEffort ?? ""}
            onChange={(e) => onChange({ ...status, thinkingEffort: e.target.value })}
            disabled={!live || !!disabled}
            aria-label="思考强度"
          >
            {(thinkingOpts.some((o) => o.value === (status.thinkingEffort ?? ""))
              ? thinkingOpts
              : [{ value: status.thinkingEffort ?? "", label: status.thinkingEffort ?? "" }, ...thinkingOpts]
            ).map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
        <button
          className="icon-btn status-icon-btn"
          onClick={cycleTheme}
          title={`主题：${themeMeta.label}（点击切换）`}
          aria-label={`主题：${themeMeta.label}，点击切换`}
        >
          {themeIcon}
        </button>
        <span className="status-gear-wrap">
          <button className="icon-btn status-icon-btn" onClick={onOpenSettings} title={updateDot ? "设置（有新版，去软件更新查看）" : "供应商配置与默认模型"} aria-label="设置">
          <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="3" />
            <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 0 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
          </svg>
          </button>
          {updateDot ? <span className="status-update-dot" aria-hidden="true" /> : null}
        </span>
      </div>
    </footer>
  );
}
