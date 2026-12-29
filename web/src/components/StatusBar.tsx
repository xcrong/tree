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
// provider/model 组合在 utils/providerCombos，与默认模型页共用同一口径（含回显兜底）.

import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, type ChangeEvent } from "react";
import { useHoverPeek } from "../hooks/useHoverPeek";
import { useLocale, useT } from "../i18n";
import { GitPushPullActions } from "./GitPushPull";
import type { ContextInfo, GitStatusInfo, ProviderInfo, Status, StatusInfo, ThreadUsage } from "../types";
import { modelThinkingOptions, resolveThinkingEffort, useValidEfforts } from "../thinking";
import { normalizeUsage } from "../utils/usage";
import { copyText } from "../utils/clipboard";
import { backendDotCls, backendIsIdle } from "../utils/backendStatus";
import { buildCombos, findCombo, parseCombo, type Combo } from "../utils/providerCombos";
import { StatusBlock } from "./PixelBlock";
import { Icon } from "./icons";
import { InflightBadge } from "./InflightBadge";
import type { InflightData } from "../hooks/useInflight";
import ui from "./ui.module.css";
import styles from "./git/git.module.css";
import shellStyles from "./shell.module.css";

// 状态栏用量即选中项（Thread/SubThread）元数据 usage（累计值）：空=未产生用量，展示占位“—”。
type UsageProp = ThreadUsage | null | undefined;



// 紧凑格式：<1000 原样，k/M 保留 1 位去尾 0（1200→1.2k，2000→2k，23400→23.4k）。
function formatCompact(n?: number): string {
  if (n == null) return "—";
  if (n < 1000) return `${n}`;
  if (n < 1_000_000) return `${(n / 1000).toFixed(1).replace(/\.0$/, "")}k`;
  return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
}

// 缓存命中率：命中 / 输入总数（后端 InputTokens 已含 Hit，见 providers.Usage 口径），
// 保留 1 位小数去尾 0；分母缺失/为 0 或命中未知返回 null（未知不冒充 0%）。
function formatCacheRate(cached?: number, input?: number): string | null {
  if (cached == null || input == null || input <= 0) return null;
  const pct = Math.min(100, Math.max(0, (cached / input) * 100));
  return `${pct.toFixed(1).replace(/\.0$/, "")}%`;
}

function UsageStats({
  usage,
  isSubThread,
}: {
  usage: UsageProp;
  /** 选中项是否为 SubThread（tooltip 尾缀“存取”分档用）；缺省按 Thread 语境。 */
  isSubThread?: boolean;
}) {
  const t = useT();
  const { input, output, cached, tps } = normalizeUsage(usage);
  const storeText = isSubThread ? t("存 SubThread 元数据") : t("存 Thread 元数据");
  const noData =
    (input == null && output == null && cached == null) ||
    (input === 0 && output === 0 && (cached == null || cached === 0));
  if (noData) {
    return (
      <span className={`${shellStyles.statusItem} ${shellStyles.dim}`} title={t("暂无用量")}>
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
  const rateText = cacheRate ? t(" / 缓存命中率 {rate}", { rate: cacheRate }) : "";
  // TPS=上轮流输出速度：>=100 取整、<100 保留 1 位小数去尾 0；<=0/缺失整项隐藏（未知不冒充 0）。
  const showTps = tps != null && tps > 0;
  const tpsText = showTps ? (tps >= 100 ? `${Math.round(tps)}` : `${Math.round(tps * 10) / 10}`) : null;
  const tpsTextFull = showTps ? t(" / 生成速度 {tps} TPS（上轮输出 ÷ 流时长）", { tps: tpsText ?? "—" }) : "";
  const hitText = showHit ? t(" / 缓存命中 {hit}", { hit }) : "";
  const full =
    showHit && input != null
      ? t("输入 {fresh}（共 {input}，命中 {hit} 已排除） / 输出 {output}{rateText}{tpsTextFull}（累计，{storeText}）", { fresh: fresh ?? "—", input, hit, output: output ?? "—", rateText, tpsTextFull, storeText })
      : t("输入 {fresh} / 输出 {output}{hitText}{rateText}{tpsTextFull}（累计，{storeText}）", { fresh: fresh ?? input ?? "—", output: output ?? "—", hitText, rateText, tpsTextFull, storeText });
  return (
    <span className={`${shellStyles.statusItem} ${shellStyles.dim} ${shellStyles.usageStats}`} title={full} aria-label={full}>
      <span className={shellStyles.usageItem} title={showHit && input != null ? t("输入 {fresh}（共 {input}，命中 {hit} 已排除）", { fresh: fresh ?? "—", input, hit }) : t("输入 {n}", { n: fresh ?? "—" })}>
        <Icon name="arrow-up" size={12} strokeWidth={2} />
        <span>{formatCompact(fresh)}</span>
      </span>
      <span className={shellStyles.usageItem} title={t("输出 {n}", { n: output ?? "—" })}>
        <Icon name="arrow-down" size={12} strokeWidth={2} />
        <span>{formatCompact(output)}</span>
      </span>
      {showHit && (
        <span className={shellStyles.usageItem} title={t("缓存命中 {n}", { n: hit })}>
          <span className={shellStyles.usageHit}>Hit</span>
          <span>{formatCompact(hit)}</span>
        </span>
      )}
      {cacheRate && (
        <span className={shellStyles.usageItem} title={t("缓存命中率 {rate}（命中 {cached} / 输入共 {input}）", { rate: cacheRate, cached: cached ?? "—", input: input ?? "—" })}>
          <span className={shellStyles.usageHit}>{t("缓存率")}</span>
          <span>{cacheRate}</span>
        </span>
      )}
      {showTps && (
        <span className={shellStyles.usageItem} title={t("生成速度 {tps} TPS（上轮输出 ÷ 流时长，含首 token 等待）", { tps: tpsText ?? "—" })}>
          <span className={shellStyles.usageHit}>TPS</span>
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
function ContextPanel({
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
  const t = useT();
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
    ? t("尚无上轮真值，上限 {limit}，阈值 {threshold}", { limit: limit > 0 ? limit : t("未知"), threshold: threshold > 0 ? threshold : t("未知") })
    : t("已用 {used}，上限 {limit}，阈值 {threshold}", { used, limit: limit > 0 ? limit : t("未知"), threshold: threshold > 0 ? threshold : t("未知") });
  return (
    <div id={id} className={shellStyles.ctxPanel} role="group" aria-label={t("上下文容量详情")}>
      <div className={shellStyles.ctxPanelTop}>
        <div className={shellStyles.ctxWindowLabel}>{t("上下文窗口")}</div>
        <div className={shellStyles.ctxBar} role="img" aria-label={barLabel}>
          <span className={shellStyles.ctxBarZone} style={{ width: `${thresholdPctOfLimit}%` }} />
          <span className={`${shellStyles.ctxBarUsed}${overThreshold ? ` ${shellStyles.over}` : ""}`} style={{ width: `${usedPctOfLimit}%` }} />
          {showTick ? <span className={shellStyles.ctxBarTick} style={{ left: `${thresholdPctOfLimit}%` }} /> : null}
        </div>
        <div className={shellStyles.ctxWindowLabels}>
          <span className={shellStyles.ctxWindowUsed}>
            {noTruth
              ? t("尚无上轮真值")
              : `${formatCompact(used)} / ${limit > 0 ? formatCompact(limit) : t("未知")}`}
          </span>
          <span title={threshold > 0 ? t("auto-compact 阈值 {n} tokens", { n: threshold }) : t("auto-compact 阈值未知")}>
            {threshold > 0 ? t("阈值 {n}", { n: formatCompact(threshold) }) : t("阈值未知")}
          </span>
        </div>
        {limitSource === "default" && limit > 0 ? (
          <div className={`${shellStyles.ctxPanelLine} ${shellStyles.warn}`}>{t("上限为默认估算值，非模型档案真值")}</div>
        ) : null}
        {limit <= 0 || limitSource === "unknown" ? (
          <div className={`${shellStyles.ctxPanelLine} ${shellStyles.warn}`}>{t("上限未知，按默认估算，不触发压缩保证")}</div>
        ) : null}
      </div>
      <div className={shellStyles.ctxPanelBottom}>
        <div className={shellStyles.ctxPanelLine}>{t("累计用量")}</div>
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
  const t = useT();
  const idBase = useId().replace(/[^a-zA-Z0-9_-]/g, "");
  const clipId = `${idBase}-clip`;
  const panelId = `${idBase}-panel`;
  const { wrapRef, open, pinned, onEnter, onLeave, onTogglePin, onFocus } = useHoverPeek();

  const used = ctx?.used ?? 0;
  const limit = ctx?.limit ?? 0;
  const threshold = ctx?.threshold ?? 0;
  const limitSource = ctx?.limitSource ?? "unknown";
  // used=0 为首轮前/压缩后无真值态：不显示百分比、树置灰（同面板口径）。
  const noTruth = ctx == null || used <= 0;
  // 上限真值已知只认模型档案：default 时 limit>0 仍是默认 300k 兜底，不冒充已知。
  const limitKnown = limit > 0 && limitSource === "profile";
  // 百分比文字仍为占上限百分比（default 时分母为估算值，title 标注来源）；无真值/上限未知时为 —。
  const percent = !noTruth && limit > 0 ? Math.round((used / limit) * 100) : null;
  const thresholdPct = !noTruth && threshold > 0 ? Math.round((used / threshold) * 100) : null;
  // 变色按已达阈值比例（threshold>0 时），无阈值回落上限口径；四舍五入后 >=70% 触发 warn
  // （如 209.4k/300k=69.8% 舍入 70%），>90% 危险；色值全走 --tree-status-* token。
  const ratioPct = threshold > 0 ? thresholdPct : percent;
  const level = noTruth || ratioPct == null ? "unknown" : ratioPct > 90 ? "danger" : ratioPct >= 70 ? "warn" : "ok";
  const levelCls = { ok: "", warn: shellStyles.warn, danger: shellStyles.danger, unknown: shellStyles.unknown }[level];
  const sourceNote =
    limitKnown
      ? t("上限来自模型档案")
      : limitSource === "default" && limit > 0
        ? t("上限为默认估算值，非模型档案真值")
        : t("上限未知");
  const title =
    ctx == null
      ? t("暂无上下文数据")
      : noTruth
        ? t("尚无上轮真值 · {note}", { note: sourceNote })
        : t("上下文 {used} / {limit}（{pct}）", { used, limit: limit > 0 ? limit : t("未知"), pct: percent != null ? `${percent}%` : "—" }) +
          (threshold > 0 && thresholdPct != null
            ? t(" · 已达阈值 {pct}%（阈值 {threshold}，距 auto-compact {gap}）", { pct: thresholdPct, threshold, gap: Math.max(0, threshold - used) })
            : "") +
          t(" · {note}", { note: sourceNote }) +
          (pinned ? t(" · 已钉住，点击收起") : t(" · 悬停看详情"));

  const fillPct = percent ?? 0;
  // clip 按 16 格算（viewBox 16×16），地平线 y15 不进 clip，常驻托底；
  // clip 形 = 矩形 ∪ 填充面中心椭圆上半（arc 上沿替代直切，填充面有冠弧感而非一刀平）。
  const clipY = 16 - (fillPct * 16) / 100;
  const clipH = (fillPct * 16) / 100;
  return (
    <span ref={wrapRef} className={shellStyles.ctxTreeWrap} onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <button
        type="button"
        className={`${ui.iconBtn} ${shellStyles.statusIconBtn} ${shellStyles.ctxTreeBtn}`}
        onClick={onTogglePin}
        onFocus={onFocus}
        onBlur={onLeave}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-label={title}
      >
        <span className={levelCls ? `${shellStyles.ctxTree} ${levelCls}` : shellStyles.ctxTree} aria-hidden="true">
          <svg viewBox="0 0 16 16" width="18" height="18" className={shellStyles.ctxTreeSvg}>
            <defs>
              <clipPath id={clipId}>
                <rect x="0" y={clipY} width="16" height={clipH} />
                <ellipse cx="8" cy={clipY} rx="4.5" ry="1" />
              </clipPath>
            </defs>
            {/* 冠部淡底常驻：低占用时整树仍读得出形状，不只剩细轮廓 */}
            <path className={shellStyles.ctxTreeBase} d={CTX_TREE_CANOPY} />
            <g clipPath={`url(#${clipId})`}>
              <path className={shellStyles.ctxTreeBody} d={CTX_TREE_CANOPY} />
              <rect className={shellStyles.ctxTreeHi} x="5" y="6" width="2" height="1" />
              <rect className={shellStyles.ctxTreeHi} x="4" y="8" width="1" height="1" />
              <rect className={shellStyles.ctxTreeLo} x="10" y="9" width="2" height="1" />
              <rect className={shellStyles.ctxTreeLo} x="9" y="10" width="2" height="1" />
              <rect className={shellStyles.ctxTreeTrunk} x="7" y="12" width="2" height="2" />
              <rect className={shellStyles.ctxTreeTrunk} x="6" y="14" width="4" height="1" />
              <rect className={shellStyles.ctxTreeTrunkHi} x="7" y="12" width="1" height="2" />
              <rect className={shellStyles.ctxTreeTrunkLo} x="8" y="12" width="1" height="2" />
            </g>
            <path className={shellStyles.ctxTreeOutline} d={CTX_TREE_CANOPY} />
            <path className={shellStyles.ctxTreeTrunkOutline} d={CTX_TREE_TRUNK_OUTLINE} />
            <rect className={shellStyles.ctxTreeGround} x="2" y="15" width="12" height="1" />
          </svg>
        </span>
        <span className={levelCls ? `${shellStyles.ctxTreePct} ${levelCls}` : shellStyles.ctxTreePct}>{percent != null ? `${percent}%` : "—"}</span>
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
  action,
  onGitAction,
  onOpenDiff,
  workdir,
}: {
  git: GitStatusInfo | null | undefined;
  /** 共享闸门飞行态（含 Git 视图写操作）：透传 GitPushPullActions 禁用按钮。 */
  busy?: boolean;
  /** 正在执行的推拉类型（仅 push/pull 飞行时有值）：标题“推送中…”并保住正在跑的钮。 */
  action?: "push" | "pull" | null;
  onGitAction?: (kind: "push" | "pull") => void;
  /** 点整段打开工作区改动 Tab（由 App 做 diff 单例聚焦）。 */
  onOpenDiff?: () => void;
  /** 选中 Thread 工作区路径（StatusBar 同源 workdir 透传）：进确认快照作身份三元组之一，变即失效。 */
  workdir?: string;
}) {
  const t = useT();
  // 回调须在早退前稳定：引用跟随 App 侧入参（handleGitAction/handleOpenDiff 本就 useCallback），勿在 JSX 内新建箭头。
  const handleOpenDiffClick = useCallback(() => onOpenDiff?.(), [onOpenDiff]);
  const handleAction = useCallback((kind: "push" | "pull") => onGitAction?.(kind), [onGitAction]);
  if (!git || !git.isGit) return null;
  const branch = git.branch ?? "";
  const hash = git.hash ?? "";
  if (!branch && !hash) return null;
  const ahead = git.ahead ?? 0;
  const behind = git.behind ?? 0;
  const staged = git.staged ?? 0;
  const unstaged = git.unstaged ?? 0;
  const untracked = git.untracked ?? 0;
  const ins = git.insertions ?? 0;
  const del = git.deletions ?? 0;
  const modified = staged + unstaged;
  const dirty = !!git.dirty;
  const full =
    `git ${branch}${hash ? ` ${hash}` : ""}` +
    (ahead > 0 ? t("（领先 {n}）", { n: ahead }) : "") +
    (behind > 0 ? t("（落后 {n}）", { n: behind }) : "") +
    t(" · 暂存 {staged} 未暂存 {unstaged} 未跟踪 {untracked} · +{ins} -{del}", { staged, unstaged, untracked, ins, del }) +
    (dirty ? t(" · 有未提交改动") : t(" · 干净"));
  return (
    <>
      <button
        type="button"
        className={`${shellStyles.statusItem} ${shellStyles.dim} ${styles.gitStatus}`}
        title={t("查看工作区改动（{full}）", { full })}
        aria-label={t("查看工作区改动（{full}）", { full })}
        onClick={handleOpenDiffClick}
      >
        <span className={dirty ? `${styles.gitBranch} ${styles.isDirty}` : styles.gitBranch} title={dirty ? t("{branch}（有未提交改动）", { branch }) : branch}>
          {branch}
          {dirty ? "*" : ""}
        </span>
        {hash ? (
          <span className={styles.gitHash} title={`commit ${hash}`}>
            {hash}
          </span>
        ) : null}
        {ahead > 0 ? (
          <span className={styles.gitItem} title={t("领先上游 {n} 个提交", { n: ahead })}>
            <Icon name="arrow-up" size={12} strokeWidth={2} />
            <span>{ahead}</span>
          </span>
        ) : null}
        {behind > 0 ? (
          <span className={styles.gitItem} title={t("落后上游 {n} 个提交", { n: behind })}>
            <Icon name="arrow-down" size={12} strokeWidth={2} />
            <span>{behind}</span>
          </span>
        ) : null}
        {modified > 0 ? (
          <span className={styles.gitItem} title={t("已跟踪改动 {modified}（暂存 {staged} + 未暂存 {unstaged}）", { modified, staged, unstaged })}>
            <span className={styles.gitMod}>~{modified}</span>
          </span>
        ) : null}
        {untracked > 0 ? (
          <span className={styles.gitItem} title={t("未跟踪文件 {n} 个", { n: untracked })}>
            <span className={styles.gitUntracked}>?{untracked}</span>
          </span>
        ) : null}
        {ins > 0 ? (
          <span className={styles.gitItem} title={t("新增 {n} 行", { n: ins })}>
            <span className={styles.gitAdd}>+{ins}</span>
          </span>
        ) : null}
        {del > 0 ? (
          <span className={styles.gitItem} title={t("删除 {n} 行", { n: del })}>
            <span className={styles.gitDel}>-{del}</span>
          </span>
        ) : null}
      </button>
      {/* 推拉按钮与确认行放在 git-status 容器之外：该容器 max-width+overflow:hidden 会裁掉尾部按钮。 */}
      <GitPushPullActions
        git={git}
        busy={!!busy}
        inflight={action ?? null}
        workdir={workdir}
        buttonClassName={`${ui.iconBtn} ${shellStyles.statusIconBtn} ${styles.gitAction}`}
        onAction={handleAction}
      />
      <span className={shellStyles.statusDiv} aria-hidden="true">
        |
      </span>
    </>
  );
}

// dotCls 四值 → 状态方块七态：ok→succeeded／busy→running／err→failed／off→pending
// （纯映射提模块级，避免每次渲染新建闭包；dotCls 由 utils/backendStatus.backendDotCls 算出。）
function statusForDot(cls: string): Status {
  return cls === "ok" ? "succeeded" : cls === "busy" ? "running" : cls === "err" ? "failed" : "pending";
}

function StatusBar({
  status,
  usage,
  context,
  git,
  gitBusy,
  gitAction,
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
  canPause,
  pausing,
  onPause,
  inflight,
  btwAvailable,
  btwOpen,
  btwRunning,
  onToggleBtw,
}: {
  status: StatusInfo;
  /** 选中 Thread累计用量（输入/输出/Hit/缓存率）：不再常驻底栏，只由容量树面板透传给 UsageStats。 */
  usage: UsageProp;
  /** 选中 Thread上下文容量（App 轮询 GET /api/threads/{id}/context），本组件只展示不拉取。 */
  context?: ContextInfo | null;
  /** 选中 Thread workdir 的 git 一眼状态（App 按 selected.id 轮询 GET /api/threads/{id}/git），非仓传 {isGit:false} 即隐藏。 */
  git?: GitStatusInfo | null;
  /** 共享写操作闸门飞行态（App 层同一把 gate）：透传给 GitStatus 禁用推拉按钮。 */
  gitBusy?: boolean;
  /** 正在执行的推拉类型（仅 push/pull 飞行时有值）：标题“推送中…”并保住该钮可见。 */
  gitAction?: "push" | "pull" | null;
  /** 推拉按钮回调（App 侧 handleGitAction 调后端 pull/push，结果 toast 统一反馈）。 */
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
  /** 选中 Thread/SubThread 为 running 时提供暂停钮；协作式暂停到真正 paused 前仍保持可见。 */
  canPause?: boolean;
  /** 暂停请求中或已请求、状态尚未落到 paused 的窗口：按钮显「暂停中…」并禁重入。 */
  pausing?: boolean;
  /** 调后端 POST /api/threads/{id}/pause。 */
  onPause?: () => void;
  /** 选中 Thread 的在途计数与明细（App 透传；两者皆空/0 时徽标不渲染）。 */
  inflight?: InflightData;
  /** 该 Thread 是否有旁路提问（有历史或在跑）才在底栏露出入口图标，干净 Thread 不占位。 */
  btwAvailable?: boolean;
  /** /btw 旁路提问面板当前是否展开（底栏入口按钮的按下态）。 */
  btwOpen?: boolean;
  /** 是否有旁路提问在跑（入口按钮亮小圆点：关窗后也能看出还有活在跑）。 */
  btwRunning?: boolean;
  /** 点底栏「旁路提问」入口：展开/收起面板（不取消在跑的一轮）。 */
  onToggleBtw?: () => void;
}) {
  const t = useT();
  const locale = useLocale();
  const live = (providers ?? []).length > 0;

  // memo 比对的是 status 整体引用；派生计算只取 provider/model 两个原始量作键，
  // backend 等瞬时文案/状态变化时不必重算下拉（App 侧 status 以 backend 为键重建，见 App useMemo）。
  const statusProviderId = status.provider;
  const statusModel = status.model ?? "";
  // 订阅后端下发档位表刷新（/api/config/defaults.validEfforts），变化重渲底栏思考下拉。
  const validLevels = useValidEfforts();
  const statusThinkingEffort = status.thinkingEffort ?? "";

  // 组合项：每个供应商 × 其有效模型列表；无模型数据仅一项默认。
  // 依赖=真实输入 providers（后端模型列表）+ 回显键 provider/model（原始量），禁空依赖。
  // 回显兜底在 buildCombos 内：status 指向的组合不在列表里时补一项保证下拉不丢回显。
  // t 进依赖：默认档 label 是译文，切语言时 t 换引用即重算（否则已加载 providers 不变会留旧语言）。
  const combos = useMemo<Combo[]>(
    () => buildCombos(providers, { providerId: statusProviderId, model: statusModel }),
    // oxlint-disable-next-line react/exhaustive-deps -- t 经 buildCombos 间接读（默认档 label 是译文），切语言需重算
    [providers, statusProviderId, statusModel, t],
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
      // 切模型：思考强度显式归一到新模型档位（旧值命中新模型档位则保留，否则取档案默认首档），
      // 不再原样携带旧模型档位，避免把新模型不支持的档位写进 Thread。
      const nextEffort = resolveThinkingEffort(
        modelThinkingOptions(providers, providerId, model, validLevels),
        statusThinkingEffort,
      );
      // 默认项 model 为空串：App 侧视为空守后端值，不传 model。
      onChange({ ...status, provider: providerId, model, thinkingEffort: nextEffort });
    },
    [onChange, status, providers, validLevels, statusThinkingEffort],
  );

  const handleThinkingChange = useCallback(
    (e: ChangeEvent<HTMLSelectElement>) => {
      onChange({ ...status, thinkingEffort: e.target.value });
    },
    [onChange, status],
  );

  // 思考强度选项：当前模型档案 ThinkingOptions 为唯一口径（缺失/空档位回落后端下发档位表），
  // 全显式档位、不前置「自动」；依赖=providers（找当前供应商档案）+ provider/model 原始量，与 combos 同口径。
  const thinkingOpts = useMemo(
    () => modelThinkingOptions(providers, statusProviderId, statusModel, validLevels),
    [providers, statusProviderId, statusModel, validLevels],
  );

  // 下拉当前值：存量值命中档位表则原样，否则按首项（档案默认档）显式展示——与后端 resolveEffort 同口径，
  // 不合成隐式兜底项（旧实现会把档案外脏值原样拼成选项，显示与模型档位对不上）。
  const shownThinkingEffort = useMemo(
    () => resolveThinkingEffort(thinkingOpts, statusThinkingEffort),
    [thinkingOpts, statusThinkingEffort],
  );
  // 灯色/空闲态只看 status.backendState（文案只展示，判定见 utils/backendStatus）——
  // 旧实现用三条文案正则反推，文案一改灯色就错（见 utils/backendStatus 注释）。
  const backendText = status.backend || "—";
  const isIdle = backendIsIdle(status.backendState);
  const dotCls = backendDotCls(status, live);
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
    <footer className={shellStyles.statusbar}>
      <div className={shellStyles.statusLeft}>
        <span className={shellStyles.statusItem} title={isIdle ? t("后端空闲") : t("后端：{text}", { text: backendText })}>
          <span className={`${shellStyles.statusDot} ${dotCls}`}>
            <StatusBlock status={statusForDot(dotCls)} />
          </span>
          {!isIdle && <span className={`${shellStyles.statusItem} ${shellStyles.dim} ${shellStyles.statusBackend}`}>{backendText}</span>}
        </span>
        {canStop ? (
          <button
            className={`${ui.iconBtn} ${shellStyles.statusIconBtn}`}
            onClick={onStop}
            disabled={!!stopping || !!pausing}
            title={stopping ? t("停止中…") : t("停止当前 Thread")}
            aria-label={stopping ? t("停止中") : t("停止当前 Thread")}
          >
            <Icon name="stop" size={12} />
          </button>
        ) : null}
        {(canPause || pausing) ? (
          <button
            className={`${ui.iconBtn} ${shellStyles.statusIconBtn}`}
            onClick={onPause}
            disabled={!!pausing || !!stopping}
            title={pausing ? t("暂停中…") : t("暂停当前 Thread")}
            aria-label={pausing ? t("暂停中") : t("暂停当前 Thread")}
          >
            <Icon name="pause" size={12} />
          </button>
        ) : null}
        <InflightBadge inflight={inflight} />
        {/* /btw 旁路提问入口：只在「有旁路提问」（有历史或在跑）的 Thread 上露图标；面板被 Esc/× 收起后从这里再打开。 */}
        {onToggleBtw && btwAvailable ? (
          <button
            type="button"
            className={btwOpen ? `${ui.iconBtn} ${shellStyles.statusIconBtn} ${shellStyles.btwEntry} ${shellStyles.isOpen}` : `${ui.iconBtn} ${shellStyles.statusIconBtn} ${shellStyles.btwEntry}`}
            onClick={onToggleBtw}
            aria-pressed={!!btwOpen}
            aria-label={t("旁路提问")}
            title={btwRunning ? t("旁路提问运行中（点击展开面板）") : t("旁路提问（/btw 也可以打开）")}
          >
            <Icon name="side-question" size={14} />
            {btwRunning ? <span className={shellStyles.btwEntryDot} aria-hidden="true" /> : null}
          </button>
        ) : null}
        {workdir ? (
          <span className={shellStyles.statusPathWrap}>
            <button
              type="button"
              className={`${shellStyles.statusItem} ${shellStyles.dim} ${shellStyles.statusPath}`}
              title={copyState === "err" ? t("复制失败，点击重试") : t("点击复制路径：{path}", { path: workdir })}
              aria-label={copyState === "err" ? t("复制路径失败，点击重试：{path}", { path: workdir }) : t("复制路径：{path}", { path: workdir })}
              onClick={handleCopyPathClick}
            >
              {workdir}
            </button>
            {copyState ? (
              <span className={copyState === "ok" ? `${shellStyles.statusPathCopied} ${shellStyles.ok}` : `${shellStyles.statusPathCopied} ${shellStyles.err}`} role="status">
                {copyState === "ok" ? t("已复制") : t("复制失败，点击重试")}
              </span>
            ) : null}
          </span>
        ) : null}
        <GitStatus git={git} busy={gitBusy} action={gitAction} onGitAction={onGitAction} onOpenDiff={onOpenDiff} workdir={workdir} />
        <ContextTree ctx={context ?? null} usage={usage} isSubThread={isSubThread} />
      </div>
      <div className={shellStyles.statusRight}>
        <label className={shellStyles.statusItem} title={disabled ? (disabledHint || t("SubThread 模型请在设置的「默认模型」配")) : t("供应商 / 模型（只改当前 Thread 的模型；默认模型在设置页配）")}>
          <select value={selectedValue} onChange={handleSelect} disabled={!live || !!disabled} aria-label={t("供应商 / 模型")}>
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
          className={shellStyles.statusItem}
          title={disabled ? (disabledHint || t("SubThread 思考强度请在设置的「默认模型」配")) : `${t("思考强度（只改当前 Thread；默认模型在设置页配）")} · Shift+Tab`}
        >
          <select
            className={shellStyles.statusThinkingSelect}
            value={shownThinkingEffort}
            onChange={handleThinkingChange}
            disabled={!live || !!disabled}
            aria-label={t("思考强度")}
          >
            {thinkingOpts.map((o) => (
              <option key={o.value} value={o.value}>
                {o.value === "off" || o.value === "none" ? (locale === "en" ? t("Off") : o.label) : t(o.label)}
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
