// 统一底栏：全宽沉底，左状态右配置（VSCode 式）。
// 左侧=当前上下文（后端状态圆点 + 模型组合选择 + 底栏容量树），右侧=模型/思考下拉（设置齿轮已搬侧栏品牌行，主题已搬设置通用区）。
// 容量树来自 GET /api/threads/{id}/context（App 轮询传入，本组件只展示）；树按钮展开就地小面板，
// 面板上段看已用/上限/距阈值与消息条数（真值口径，无本地估算拆解），下段收累计输入/输出/Hit/缓存率（UsageStats 只搬位置，计算口径不变）。
// 空闲 connected 不占文案只留圆点；running/失败/离线等才显示文字，避免文案跳动.
// 选项全部来自后端 GET /api/providers（每个供应商 × 其有效模型列表，去重合并当前模型置首位；
// 无档案的供应商仅一项“id / （默认）”），文案格式 `provider / model`；
// 当前生效项沿用后端 current 口径（provider 对且 model 对），由 App 传入的 status 回显；
// 离线时下拉仅占位（“—”），不提供可选手感。
// 主题三态工具在 utils/theme（main.tsx 首屏 initTheme 防闪，Settings 通用区切换），本文件不再寄居导出；
// provider/model 组合在 utils/providerCombos，与子线程默认共用同一口径（含回显兜底）.

import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, type ChangeEvent, type MouseEvent as ReactMouseEvent } from "react";
import type { ContextInfo, GitStatusInfo, ProviderInfo, Status, StatusInfo, ThreadUsage } from "../types";
import { profileThinkingOptions, thinkingOptionsForModel } from "../thinking";
import { normalizeUsage } from "../utils/usage";
import { copyText } from "../utils/clipboard";
import { buildCombos, findCombo, parseCombo, type Combo } from "../utils/providerCombos";
import { StatusBlock } from "./PixelBlock";
import { Icon } from "./icons";

// 状态栏用量即选中项（Thread/SubThread）元数据 usage（累计值）：空=未产生用量，展示占位“—”。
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

export function UsageStats({
  usage,
  isSubThread,
}: {
  usage: UsageProp;
  /** 选中项是否为 SubThread（tooltip 尾缀“存取”分档用）；缺省按 Thread 语境。 */
  isSubThread?: boolean;
}) {  const { input, output, cached, tps } = normalizeUsage(usage);
  const storeText = isSubThread ? "存 SubThread 元数据" : "存 Thread 元数据";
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
  // TPS=上轮流输出速度：>=100 取整、<100 保留 1 位小数去尾 0；<=0/缺失整项隐藏（未知不冒充 0）。
  const showTps = tps != null && tps > 0;
  const tpsText = showTps ? (tps >= 100 ? `${Math.round(tps)}` : `${Math.round(tps * 10) / 10}`) : null;
  const tpsTextFull = showTps ? ` / 生成速度 ${tpsText} TPS（上轮输出 ÷ 流时长）` : "";
  const full =
    showHit && input != null
      ? `输入 ${fresh ?? "—"}（共 ${input}，命中 ${hit} 已排除） / 输出 ${output ?? "—"}${rateText}${tpsTextFull}（累计，${storeText}）`
      : `输入 ${fresh ?? input ?? "—"} / 输出 ${output ?? "—"}${showHit ? ` / 缓存命中 ${hit}` : ""}${rateText}${tpsTextFull}（累计，${storeText}）`;
  return (
    <span className="status-item dim usage-stats" title={full} aria-label={full}>
      <span className="usage-item" title={showHit && input != null ? `输入 ${fresh}（共 ${input}，命中 ${hit} 已排除）` : `输入 ${fresh ?? "—"}`}>
        <Icon name="arrow-up" size={12} strokeWidth={2} />
        <span>{formatCompact(fresh)}</span>
      </span>
      <span className="usage-item" title={`输出 ${output ?? "—"}`}>
        <Icon name="arrow-down" size={12} strokeWidth={2} />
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
      {showTps && (
        <span className="usage-item" title={`生成速度 ${tpsText} TPS（上轮输出 ÷ 流时长，含首 token 等待）`}>
          <span className="usage-hit">TPS</span>
          <span>{tpsText}</span>
        </span>
      )}
    </span>
  );
}

// ---- 底栏上下文容量：一棵 16 viewBox 小树 + 就地小面板（树与面板同一安全岛） ----
// 后端只给真值总量（Used 上轮 InputTokens），不再做本地估算拆解，
// 故不画构成条；面板上段一条横条同示已用/阈值/上限（抄 Context Window 范式）：
// 已用段 + 已用到阈值的淡色区 + 阈值刻度，条下左“已用/上限”、右“阈值”，不放百分比。
export function ContextPanel({
  ctx,
  usage,
  id,
  isSubThread,
}: {
  ctx: ContextInfo | null;
  usage: UsageProp;
  id?: string;
  /** 选中项是否为 SubThread（累计段范围标注用）；缺省按 Thread 语境。 */
  isSubThread?: boolean;
}) {
  const used = ctx?.used ?? 0;
  const limit = ctx?.limit ?? 0;
  const threshold = ctx?.threshold ?? 0;
  const limitSource = ctx?.limitSource ?? "unknown";
  // used=0 为首轮前/压缩后清零待下轮的无真值态，不冒充已用 0。
  const noTruth = used <= 0;
  // 横条占比一律以 limit 为全长：已用段宽、阈值区宽与刻度位置同源，夹到 100 防脏值溢出。
  const usedPctOfLimit = !noTruth && limit > 0 ? Math.min(100, (used / limit) * 100) : 0;
  const thresholdPctOfLimit = threshold > 0 && limit > 0 ? Math.min(100, (threshold / limit) * 100) : 0;
  const showTick = threshold > 0 && limit > 0;
  // 已越阈值（下一轮迭代才触发压缩的窗口内）已用段转 warn，与树变色同信号。
  const overThreshold = !noTruth && threshold > 0 && used >= threshold;
  const barLabel = noTruth
    ? `尚无上轮真值，上限 ${limit > 0 ? limit : "未知"}，阈值 ${threshold > 0 ? threshold : "未知"}`
    : `已用 ${used}，上限 ${limit > 0 ? limit : "未知"}，阈值 ${threshold > 0 ? threshold : "未知"}`;
  return (
    <div id={id} className="ctx-panel" role="group" aria-label="上下文容量详情">
      <div className="ctx-panel-top">
        <div className="ctx-window-label">上下文窗口</div>
        <div className="ctx-bar" role="img" aria-label={barLabel}>
          <span className="ctx-bar-zone" style={{ width: `${thresholdPctOfLimit}%` }} />
          <span className={`ctx-bar-used${overThreshold ? " over" : ""}`} style={{ width: `${usedPctOfLimit}%` }} />
          {showTick ? <span className="ctx-bar-tick" style={{ left: `${thresholdPctOfLimit}%` }} /> : null}
        </div>
        <div className="ctx-window-labels">
          <span className="ctx-window-used">
            {noTruth
              ? "尚无上轮真值"
              : `${formatCompact(used)} / ${limit > 0 ? formatCompact(limit) : "未知"}`}
          </span>
          <span title={threshold > 0 ? `auto-compact 阈值 ${threshold} tokens` : "auto-compact 阈值未知"}>
            {threshold > 0 ? `阈值 ${formatCompact(threshold)}` : "阈值未知"}
          </span>
        </div>
        {limitSource === "default" && limit > 0 ? (
          <div className="ctx-panel-line warn">上限为默认估算值，非模型档案真值</div>
        ) : null}
        {limit <= 0 || limitSource === "unknown" ? (
          <div className="ctx-panel-line warn">上限未知，按默认估算，不触发压缩保证</div>
        ) : null}
      </div>
      <div className="ctx-panel-bottom">
        <div className="ctx-panel-line">累计用量</div>
        <UsageStats usage={usage} isSubThread={isSubThread} />
      </div>
    </div>
  );
}

// 轮廓树造型：16×16 橡树剪影（冠 x3~13 y3~13 / 干 x7~8 y12~14 / 基 x6~9 y14~15 / 地平线 y15）。
// 叶自下而上按 percent 裁剪：clip 只包“填充层”（冠体+光影+树干），轮廓线与地平线常驻，不引新依赖。
const CTX_TREE_CANOPY =
  "M7 3H9V4H10V5H11V6H12V8H13V10H12V11H11V12H10V13H6V12H5V11H4V10H3V8H4V6H5V5H6V4H7Z";
const CTX_TREE_TRUNK_OUTLINE = "M7 12H9V14H10V15H6V14H7Z";

export function ContextTree({
  ctx,
  usage,
  isSubThread,
}: {
  ctx: ContextInfo | null;
  usage: UsageProp;
  /** 选中项是否为 SubThread（透传面板累计段范围标注）；缺省按 Thread 语境。 */
  isSubThread?: boolean;
}) {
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
  const threshold = ctx?.threshold ?? 0;
  const limitSource = ctx?.limitSource ?? "unknown";
  // used=0 为首轮前/压缩后无真值态：不显示百分比、树置灰（同面板口径）。
  const noTruth = ctx == null || used <= 0;
  // 上限真值已知只认模型档案：default 时 limit>0 仍是 200k 兜底估算，不冒充已知。
  const limitKnown = limit > 0 && limitSource === "profile";
  // 百分比文字仍为占上限百分比（default 时分母为估算值，title 标注来源）；无真值/上限未知时为 —。
  const percent = !noTruth && limit > 0 ? Math.round((used / limit) * 100) : null;
  const thresholdPct = !noTruth && threshold > 0 ? Math.round((used / threshold) * 100) : null;
  // 变色按已达阈值比例（threshold>0 时），无阈值回落上限口径；四舍五入后 >=70% 触发 warn
  // （如 209.4k/300k=69.8% 舍入 70%），>90% 危险；色值全走 --tree-status-* token。
  const ratioPct = threshold > 0 ? thresholdPct : percent;
  const level = noTruth || ratioPct == null ? "unknown" : ratioPct > 90 ? "danger" : ratioPct >= 70 ? "warn" : "ok";
  const sourceNote =
    limitKnown
      ? "上限来自模型档案"
      : limitSource === "default" && limit > 0
        ? "上限为默认估算值，非模型档案真值"
        : "上限未知";
  const title =
    ctx == null
      ? "暂无上下文数据"
      : noTruth
        ? `尚无上轮真值 · ${sourceNote}`
        : `上下文 ${used} / ${limit > 0 ? limit : "未知"}（${percent != null ? `${percent}%` : "—"}）` +
          (threshold > 0 && thresholdPct != null
            ? ` · 已达阈值 ${thresholdPct}%（阈值 ${threshold}，距 auto-compact ${Math.max(0, threshold - used)}）`
            : "") +
          ` · ${sourceNote}` +
          (pinned ? " · 已钉住，点击收起" : " · 悬停看详情");

  // 计时器清理只碰 ref、收起只用稳定 setter，故可恒稳；稳定后 hover/开关回调才不会每帧换引用。
  const clearEnter = useCallback(() => {
    if (enterTimer.current !== undefined) window.clearTimeout(enterTimer.current);
    enterTimer.current = undefined;
  }, []);
  const clearLeave = useCallback(() => {
    if (leaveTimer.current !== undefined) window.clearTimeout(leaveTimer.current);
    leaveTimer.current = undefined;
  }, []);
  const close = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned(false);
    setPreview(false);
  }, [clearEnter, clearLeave]);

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
  }, [open, close]);

  useEffect(() => () => { clearEnter(); clearLeave(); }, [clearEnter, clearLeave]);

  // hover 300ms 预展；移出 200ms 延时收（钉住态由 pinned 保住），给树→面板之间留移动余量。
  const onEnter = useCallback(() => {
    clearLeave();
    if (!pinned && enterTimer.current === undefined) {
      enterTimer.current = window.setTimeout(() => { enterTimer.current = undefined; setPreview(true); }, 300);
    }
  }, [clearLeave, pinned]);
  const onLeave = useCallback(() => {
    clearEnter();
    if (leaveTimer.current === undefined) {
      leaveTimer.current = window.setTimeout(() => { leaveTimer.current = undefined; setPreview(false); }, 200);
    }
  }, [clearEnter]);
  const onTogglePin = useCallback(() => {
    clearEnter();
    clearLeave();
    setPinned((v) => !v);
    setPreview(false);
  }, [clearEnter, clearLeave]);
  const onFocusTree = useCallback(() => {
    clearLeave();
    setPreview(true);
  }, [clearLeave]);

  const fillPct = percent ?? 0;
  // clip 按 16 格算（viewBox 16×16），地平线 y15 不进 clip，常驻托底；
  // clip 形 = 矩形 ∪ 填充面中心椭圆上半（arc 上沿替代直切，填充面有冠弧感而非一刀平）。
  const clipY = 16 - (fillPct * 16) / 100;
  const clipH = (fillPct * 16) / 100;
  return (
    <span ref={wrapRef} className="ctx-tree-wrap" onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <button
        type="button"
        className="icon-btn status-icon-btn ctx-tree-btn"
        onClick={onTogglePin}
        onFocus={onFocusTree}
        onBlur={onLeave}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-label={title}
      >
        <span className={`ctx-tree ${level}`} aria-hidden="true">
          <svg viewBox="0 0 16 16" width="18" height="18" className="ctx-tree-svg">
            <defs>
              <clipPath id={clipId}>
                <rect x="0" y={clipY} width="16" height={clipH} />
                <ellipse cx="8" cy={clipY} rx="4.5" ry="1" />
              </clipPath>
            </defs>
            {/* 冠部淡底常驻：低占用时整树仍读得出形状，不只剩细轮廓 */}
            <path className="ctx-tree-base" d={CTX_TREE_CANOPY} />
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
      {open ? <ContextPanel id={panelId} ctx={ctx} usage={usage} isSubThread={isSubThread} /> : null}
    </span>
  );
}

// 底栏 git 一眼状态：选中 Thread workdir 的分支/hash/前后计数/改动行（后端 GET /api/threads/{id}/git）。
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
  workdir,
}: {
  git: GitStatusInfo | null | undefined;
  /** 推拉飞行态：非空时两按钮都禁用，正在执行的那个 title 显示 …中。 */
  busy?: "push" | "pull" | null;
  /** 推拉结果短提示：纯展示，消失计时由 App 侧管。 */
  notice?: { ok: boolean; text: string } | null;
  onGitAction?: (kind: "push" | "pull") => void;
  /** 点整段打开工作区改动 Tab（由 App 做 diff 单例聚焦）。 */
  onOpenDiff?: () => void;
  /** 选中 Thread 工作区路径（StatusBar 同源 workdir 透传）：进确认快照作身份三元组之一，变即失效。 */
  workdir?: string;
}) {
  // 回调须在早退前稳定：引用跟随 App 侧入参（handleGitAction/handleOpenDiff 本就 useCallback），勿在 JSX 内新建箭头。
  const handleOpenDiffClick = useCallback(() => onOpenDiff?.(), [onOpenDiff]);
  // 推拉两步确认：图标钮只展开确认行（再点同钮收起），确认钮才真正执行；stopPropagation 与原直推逻辑一致防外层面板误关。
  // arm 时快照 {kind, branch, upstream, workdir}：身份三元组任一变化（切 Thread/新分支/换 upstream/换 workdir，
  // 含 5s 轮询替换 git 快照）即失效；ahead/behind 数值不入快照，同分支正常增减不失效。
  const currentBranch = git?.branch ?? "";
  const currentUpstream = git?.upstream ?? "";
  const currentWorkdir = workdir ?? "";
  const [pendingConfirm, setPendingConfirm] = useState<{ kind: "push" | "pull"; branch: string; upstream: string; workdir: string } | null>(null);
  // 渲染期派生遮蔽：快照与当前三元组不全等本帧即视为无确认（不露旧对象配新文案的一拍闪烁）；
  // 全部渲染面（标题/aria-expanded/确认行/钮文案）只认 activePending，raw pendingConfirm 不进 JSX。
  const activePending =
    pendingConfirm != null &&
    pendingConfirm.branch === currentBranch &&
    pendingConfirm.upstream === currentUpstream &&
    pendingConfirm.workdir === currentWorkdir
      ? pendingConfirm
      : null;
  // 失效清理 effect（早退前无条件 hook）：派生已遮蔽，effect 只把陈旧快照落盘清空防切回原三元组复活；
  // 清一次即止（null 后守卫不成立不再 setState），不构成渲染循环。
  useEffect(() => {
    if (pendingConfirm != null && activePending == null) setPendingConfirm(null);
  }, [pendingConfirm, activePending]);
  const handlePushClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      setPendingConfirm(activePending?.kind === "push" ? null : { kind: "push", branch: currentBranch, upstream: currentUpstream, workdir: currentWorkdir });
    },
    [activePending, currentBranch, currentUpstream, currentWorkdir],
  );
  const handlePullClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      setPendingConfirm(activePending?.kind === "pull" ? null : { kind: "pull", branch: currentBranch, upstream: currentUpstream, workdir: currentWorkdir });
    },
    [activePending, currentBranch, currentUpstream, currentWorkdir],
  );
  const handleConfirmClick = useCallback(
    (e: ReactMouseEvent) => {
      e.stopPropagation();
      // 执行前再校验快照全等：派生遮蔽的是渲染面，这里兜点击竞态；不等只清不执行，绝不替漂移对象动手。
      if (
        !pendingConfirm ||
        pendingConfirm.branch !== currentBranch ||
        pendingConfirm.upstream !== currentUpstream ||
        pendingConfirm.workdir !== currentWorkdir
      ) {
        setPendingConfirm(null);
        return;
      }
      const kind = pendingConfirm.kind;
      setPendingConfirm(null);
      onGitAction?.(kind);
    },
    [pendingConfirm, currentBranch, currentUpstream, currentWorkdir, onGitAction],
  );
  const handleCancelConfirmClick = useCallback(
    (e: ReactMouseEvent) => { e.stopPropagation(); setPendingConfirm(null); },
    [],
  );
  if (!git || !git.isGit) return null;
  const branch = git.branch ?? "";
  const hash = git.hash ?? "";
  if (!branch && !hash) return null;
  const upstream = git.upstream ?? "";
  const isBusy = !!busy;
  const ahead = git.ahead ?? 0;
  const behind = git.behind ?? 0;
  // 无可推 / 无可拉就不露按钮（跨 Thread 切回来也不会看见一个废按钮）；计数为真值靠后端后台 fetch。
  const showPush = upstream !== "" && (ahead > 0 || busy === "push");
  const showPull = upstream !== "" && (behind > 0 || busy === "pull");
  const pushTitle = busy === "push" ? "推送中…" : activePending?.kind === "push" ? `确认推送 ${branch} 到 ${upstream}（领先 ${ahead}）` : `推送 ${branch} 到 ${upstream}（需确认）`;
  const pullTitle = busy === "pull" ? "拉取中…" : activePending?.kind === "pull" ? `确认拉取 ${branch} → ${upstream}（落后 ${behind}）` : `拉取 ${upstream} 并快进合并（不产生 merge commit，需确认）`;
  // 确认行文案：分支与 upstream 同显，计数取现有 git.ahead/git.behind 真值字段；busy 时不露确认行（飞行态与反馈不变）。
  const confirmVisible = !isBusy && ((activePending?.kind === "push" && showPush) || (activePending?.kind === "pull" && showPull));
  const confirmText = activePending
    ? `${activePending.kind === "push" ? "推送" : "拉取"} ${branch} → ${upstream}` +
      (activePending.kind === "push" ? `（领先 ${ahead}）` : `（落后 ${behind}，快进合并）`)
    : "";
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
        onClick={handleOpenDiffClick}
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
            <Icon name="arrow-up" size={12} strokeWidth={2} />
            <span>{ahead}</span>
          </span>
        ) : null}
        {behind > 0 ? (
          <span className="git-item" title={`落后上游 ${behind} 个提交`}>
            <Icon name="arrow-down" size={12} strokeWidth={2} />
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
              onClick={handlePushClick}
              disabled={isBusy}
              aria-expanded={activePending?.kind === "push"}
              title={pushTitle}
              aria-label={pushTitle}
            >
              <Icon name="git-push" size={12} strokeWidth={2} />
            </button>
          ) : null}
          {showPull ? (
            <button
              className="icon-btn status-icon-btn git-action"
              onClick={handlePullClick}
              disabled={isBusy}
              aria-expanded={activePending?.kind === "pull"}
              title={pullTitle}
              aria-label={pullTitle}
            >
              <Icon name="git-pull" size={12} strokeWidth={2} />
            </button>
          ) : null}
        </span>
      ) : null}
      {confirmVisible ? (
        <span className="git-confirm" role="group" aria-label={confirmText}>
          <span className="git-confirm-text">{confirmText}</span>
          <button
            type="button"
            className="git-confirm-btn"
            onClick={handleConfirmClick}
            title={confirmText}
            aria-label={confirmText}
          >
            {activePending?.kind === "push" ? "确认推送" : "确认拉取"}
          </button>
          <button
            type="button"
            className="btn-ghost git-confirm-cancel"
            onClick={handleCancelConfirmClick}
            title="取消"
            aria-label="取消"
          >
            取消
          </button>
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

// dotCls 四值 → 状态方块七态：ok→succeeded／busy→running／err→failed／off→pending
// （纯映射提模块级，避免每次渲染新建闭包；取值逻辑仍在 StatusBar 内 dotCls 处。）
function statusForDot(cls: string): Status {
  return cls === "ok" ? "succeeded" : cls === "busy" ? "running" : cls === "err" ? "failed" : "pending";
}

function StatusBar({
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
  disabled,
  isSubThread,
  disabledHint,
  workdir,
  canStop,
  stopping,
  onStop,
}: {
  status: StatusInfo;
  /** 选中 Thread累计用量（输入/输出/Hit/缓存率）：不再常驻底栏，只由容量树面板透传给 UsageStats。 */
  usage: UsageProp;
  /** 选中 Thread上下文容量（App 轮询 GET /api/threads/{id}/context），本组件只展示不拉取。 */
  context?: ContextInfo | null;
  /** 选中 Thread workdir 的 git 一眼状态（App 按 selected.id 轮询 GET /api/threads/{id}/git），非仓传 {isGit:false} 即隐藏。 */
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
  disabled?: boolean;
  /** 选中项是否为 SubThread，累计段范围标注用，与 disabled 无关；缺省按 Thread 语境。 */
  isSubThread?: boolean;
  disabledHint?: string;
  /** 当前 Thread 工作区路径（选中 Thread 的 workspaces[0].Path），空则不展示。 */
  workdir?: string;
  /** 选中 Thread/SubThread 为 running 时才为 true，底栏渲染停止键。 */
  canStop?: boolean;
  /** 中断请求飞行中：按钮禁用防重入。 */
  stopping?: boolean;
  /** 调后端 POST /api/threads/{id}/interrupt 中断选中项。 */
  onStop?: () => void;
}) {
  const live = (providers ?? []).length > 0;

  // memo 比对的是 status 整体引用；派生计算只取 provider/model 两个原始量作键，
  // backend 等瞬时文案变化时不必重算下拉（App 侧 status 以 backendText 为键重建，见 App useMemo）。
  const statusProviderId = status.provider;
  const statusModel = status.model ?? "";
  const statusThinkingEffort = status.thinkingEffort ?? "";

  // 组合项：每个供应商 × 其有效模型列表；无模型数据仅一项默认。
  // 依赖=真实输入 providers（后端模型列表）+ 回显键 provider/model（原始量），禁空依赖。
  // 回显兜底在 buildCombos 内：status 指向的组合不在列表里时补一项保证下拉不丢回显。
  const combos = useMemo<Combo[]>(
    () => buildCombos(providers, { providerId: statusProviderId, model: statusModel }),
    [providers, statusProviderId, statusModel],
  );

  const selectedValue = useMemo(() => {
    const hit = findCombo(combos, statusProviderId, statusModel);
    return hit ? hit.value : "";
  }, [combos, statusProviderId, statusModel]);

  // 稳定处理器：闭包实取 onChange（App 稳定适配层）与 status 全量（展开保留三字段外字段），故依赖二者整体。
  const handleSelect = useCallback(
    (e: ChangeEvent<HTMLSelectElement>) => {
      const raw = e.target.value;
      if (!raw) return;
      const { provider: providerId, model } = parseCombo(raw);
      // 默认项 model 为空串：App 侧视为空守后端值，不传 model。
      onChange({ ...status, provider: providerId, model });
    },
    [onChange, status],
  );

  const handleThinkingChange = useCallback(
    (e: ChangeEvent<HTMLSelectElement>) => {
      onChange({ ...status, thinkingEffort: e.target.value });
    },
    [onChange, status],
  );

  // 思考强度选项：当前模型的档案 ThinkingOptions 优先（第一项即默认，原样透传，仅前置自动），
  // 档案缺失/空档位时回落发现档位（本栏无 details 源，直接回落内置表；表单内有 details 时走 details）。
  // 依赖=providers（找当前供应商档案）+ provider/model 原始量（定位模型档案），与 combos 同口径。
  const thinkingOpts = useMemo(() => {
    const statusProvider = (providers ?? []).find((x) => x.id === statusProviderId);
    const profOpts = profileThinkingOptions(statusProvider?.modelProfiles, statusModel);
    return thinkingOptionsForModel(undefined, statusModel, profOpts);
  }, [providers, statusProviderId, statusModel]);

  // 下拉实际选项：当前思考强度不在档位表时前置一项兜底（原 JSX 内三元每次新建数组/对象，现随档位+当前值缓存）。
  const thinkingSelectOpts = useMemo(
    () =>
      thinkingOpts.some((o) => o.value === statusThinkingEffort)
        ? thinkingOpts
        : [{ value: statusThinkingEffort, label: statusThinkingEffort }, ...thinkingOpts],
    [thinkingOpts, statusThinkingEffort],
  );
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
  // 工作区路径点击复制：路径常驻不消失，成功/失败在路径旁短显提示，1800ms 后收起。
  // 反馈绑定当时 workdir，切 Thread 后 workdir 变了自动失效，不用 effect 复位。
  const [copyFeedback, setCopyFeedback] = useState<{ forWorkdir: string; ok: boolean } | null>(null);
  const copyTimer = useRef<number | undefined>(undefined);
  // 清计时只碰 ref 故恒稳；复制实取 workdir（切 Thread 后须拷新路径），反馈绑定同值，不可空依赖。
  const clearCopyTimer = useCallback(() => {
    if (copyTimer.current !== undefined) window.clearTimeout(copyTimer.current);
    copyTimer.current = undefined;
  }, []);
  useEffect(() => () => clearCopyTimer(), [clearCopyTimer]);
  const handleCopyPath = useCallback(async () => {
    if (!workdir) return;
    clearCopyTimer();
    const ok = await copyText(workdir);
    setCopyFeedback({ forWorkdir: workdir, ok });
    copyTimer.current = window.setTimeout(() => setCopyFeedback(null), 1800);
  }, [workdir, clearCopyTimer]);
  const handleCopyPathClick = useCallback(() => { void handleCopyPath(); }, [handleCopyPath]);
  const copyState =
    copyFeedback && copyFeedback.forWorkdir === workdir ? (copyFeedback.ok ? "ok" : "err") : null;

  return (
    <footer className="statusbar">
      <div className="status-left">
        <span className="status-item" title={isIdle ? "后端空闲" : `后端：${backendText}`}>
          <span className={`status-dot ${dotCls}`}>
            <StatusBlock status={statusForDot(dotCls)} />
          </span>
          {!isIdle && <span className="status-item dim status-backend">{backendText}</span>}
        </span>
        {canStop ? (
          <button
            className="icon-btn status-icon-btn"
            onClick={onStop}
            disabled={!!stopping}
            title={stopping ? "停止中…" : "停止当前 Thread"}
            aria-label={stopping ? "停止中" : "停止当前 Thread"}
          >
            <Icon name="stop" size={12} />
          </button>
        ) : null}
        {workdir ? (
          <span className="status-path-wrap">
            <button
              type="button"
              className="status-item dim status-path"
              title={copyState === "err" ? "复制失败，点击重试" : `点击复制路径：${workdir}`}
              aria-label={copyState === "err" ? `复制路径失败，点击重试：${workdir}` : `复制路径：${workdir}`}
              onClick={handleCopyPathClick}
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
        <GitStatus git={git} busy={gitBusy} notice={gitNotice} onGitAction={onGitAction} onOpenDiff={onOpenDiff} workdir={workdir} />
        <ContextTree ctx={context ?? null} usage={usage} isSubThread={isSubThread} />
      </div>
      <div className="status-right">
        <label className="status-item" title={disabled ? (disabledHint || "SubThread 模型请在设置的「子线程默认」配") : "供应商 / 模型（主模型，SubThread 在设置的「子线程默认」配）"}>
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
          title={disabled ? (disabledHint || "SubThread 思考强度请在设置的「子线程默认」配") : "思考强度（Thread；SubThread 在设置的「子线程默认」配）"}
        >
          <select
            className="status-thinking-select"
            value={status.thinkingEffort ?? ""}
            onChange={handleThinkingChange}
            disabled={!live || !!disabled}
            aria-label="思考强度"
          >
            {thinkingSelectOpts.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
      </div>
    </footer>
  );
}

// 流式期 App 每帧重渲（live delta）时，props 引用未变的帧在此整棵跳过（含 combos/轮询段展示）；
// 真输入变化（status/providers/git/context 等引用或值变）照常重渲，行为与未包 memo 一致。默认导出名/签名不变。
export default memo(StatusBar);
