import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Icon } from "./icons";
import type { QuoteInfo } from "../types";
import { formatTimeLong } from "../utils/time";
import { ReasoningDetails } from "./ReasoningDetails";
import { ToolItemView } from "./toolrun";
import { groupBody, groupTitle, type GroupSeqItem } from "./segPlan";
import { MemoMarkdown } from "./markdownParts";
import { splitUserParts, parseUserInline, type InlineNode, type UserPart } from "./userParts";
import { quoteSnippet } from "./quoteText";
import { revealQuoteSource } from "./quoteAnchor";
import { useCommentsContext } from "./CommentsContext";
import { splitAtPathMentions, parseWorkspacePath } from "../utils/pathLink";
import { useOpenFile, PathChip, type OpenFileContextValue } from "./openFile";
import { useT } from "../i18n";
import ui from "./ui.module.css";
import streamStyles from "./stream.module.css";

// 行内渲染：只把 inlineText 产出的行内标记还原成语义标签，块级 markdown 仍是字面文本；
// 若有打开文件的 Provider，行内 code / @path 里的工作区相对路径或允许的绝对路径渲染成可点 chip。
function renderInline(nodes: InlineNode[], open: OpenFileContextValue | null): ReactNode {
  return nodes.map((n, i) => {
    switch (n.t) {
      case "text":
        if (!open) return n.text;
        return splitAtPathMentions(n.text).map((p, j) =>
          p.t === "path" ? <PathChip key={j} link={p.link} label={p.text} open={open} /> : p.text,
        );
      case "strong":
        return <strong key={i}>{renderInline(n.children, open)}</strong>;
      case "em":
        return <em key={i}>{renderInline(n.children, open)}</em>;
      case "strike":
        return <del key={i}>{renderInline(n.children, open)}</del>;
      case "code": {
        const link = open ? parseWorkspacePath(n.text) : null;
        return link && open !== null ? <PathChip key={i} link={link} label={n.text} open={open} /> : <code key={i}>{n.text}</code>;
      }
      case "link":
        return (
          <a key={i} href={n.href} target="_blank" rel="noreferrer">
            {renderInline(n.children, open)}
          </a>
        );
    }
  });
}

// 长发言折叠高度：4 行 × --tree-font-md(14px) × 1.7 行高 = 95.2px，与 --tree-user-clamp 同一个数。
const USER_CLAMP_PX = 96;
// 预量提前量：进入视口前这么远就先把折叠判定算好，滚动时看不到"展开态闪一下再收起"。
const PRIME_MARGIN = "1200px 0px";

// user 文本块：代码围栏用 .user-code 直出，其余段落是普通正文段落。
// 着色已上移到外层 .user-turn 色带，段内不再自带引用符，避免色带里再套一层竖线。
// 超长发言折成 4 行 + 底部渐隐，按钮展开全文。
// actions 由调用方给（SegView 传 MsgActions）：消息级操作条与"用户块"解耦，助手正文能复用同一组件；
// 挂在 .user-text-wrap 内（该壳已是 position:relative），由它定位到右上角。
export function UserTextBlock({ text, blockKey, actions }: { text: string; blockKey?: string; actions?: ReactNode }) {
  const t = useT();
  const openCtx = useOpenFile();
  const parts: UserPart[] = splitUserParts(text);
  const ref = useRef<HTMLDivElement>(null);
  const [tall, setTall] = useState(false);
  const [open, setOpen] = useState(false);

  // 量高必须门控：.seg 是 content-visibility:auto，挂载期逐个读 scrollHeight 会强制渲染离屏段，
  // 把长 Thread 的挂载成本从"几屏"抬成"全篇"；故先在 .scroll 外扩 1200px 内预量，量过即断开观察。
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    let ro: ResizeObserver | null = null;
    // 折叠态下 scrollHeight 仍是全文高度（overflow:hidden 不缩内容），量高不受折叠态影响。
    const check = () => setTall(el.scrollHeight > USER_CLAMP_PX + 1);
    const io = new IntersectionObserver(
      (entries) => {
        if (!entries.some((e) => e.isIntersecting)) return;
        io.disconnect();
        check();
        // 改窗 / 收侧栏 / 关右面板都会改行数，宽度变了要重判。
        ro = new ResizeObserver(check);
        ro.observe(el);
      },
      { root: el.closest(`.${streamStyles.scroll}`), rootMargin: PRIME_MARGIN },
    );
    io.observe(el);
    return () => {
      io.disconnect();
      ro?.disconnect();
    };
  }, [text]);

  return (
    <div className={streamStyles.userTextWrap}>
      {actions}
      {/* 折叠是 CSS 常态（.user-text 恒带 max-height），不靠 JS 判高：判定要等 IO 异步回来，
          首帧会先按全文撑高再塌回去，发送/切 Thread 时整条流会跳一下。 */}
      <div className={`${streamStyles.userText}${open ? ` ${streamStyles.isOpen}` : ""}`} data-block={blockKey} ref={ref}>
        {parts.map((p, i) =>
          p.t === "code" ? (
            <pre className={streamStyles.userCode} key={i} tabIndex={open || !tall ? 0 : -1} role="region" aria-label={t("代码块")}>
              {p.text}
            </pre>
          ) : (
            <div className={streamStyles.userPara} key={i}>
              {renderInline(parseUserInline(p.text), openCtx)}
            </div>
          ),
        )}
      </div>
      {/* 折起态按钮浮在渐隐带上（绝对定位）：按钮晚一帧出现也只是淡入，不占高度、不推版。
          展开态按钮回到流里跟在末尾、贴右（.user-text-wrap 列向 flex + align-self:flex-end），
          与折起态右下角同一右缘，来回切换不横跳。 */}
      {tall && (
        <button
          type="button"
          className={`${streamStyles.userTurnToggle}${open ? "" : ` ${streamStyles.isFloat}`}`}
          aria-expanded={open}
          title={open ? t("收起这条发言") : t("展开这条发言的全文")}
          onClick={() => setOpen((o) => !o)}
        >
          {open ? t("收起") : t("展开全文")}
        </button>
      )}
    </div>
  );
}

// user 引用块（引用前文 + 评论）：Word 评论式呈现——源文已在历史里持久高亮，这里只留「引用前文」label
// 与评论正文；点 label 回源（定位不到时退化为原地展开存储的引文摘录兜底，防源段被压缩后丢上下文）。
// 外层复用 .user-text-wrap 定位壳（MsgActions 浮条挂点同口径），不套 .user-text 的 4 行折叠与渐隐遮罩。
// 源文高亮由 ThreadHistory 侧统一按锚算（见 quoteAnchor.ts），这里只渲染卡片本体。
export function UserQuoteCard({ quote, actions }: { quote: QuoteInfo; actions?: ReactNode }) {
  const t = useT();
  const ctx = useCommentsContext();
  const [open, setOpen] = useState(false);
  // 关联了边注评论：只出小 label，点它跳侧栏评论卡（评论已删时由 jumpToComment 弹 toast）。
  // 无 Provider（单测等）退回旧引用块行为。
  const linked = Boolean(quote.commentId) && ctx !== null;
  const onLabel = () => {
    if (linked) {
      ctx?.jumpToComment(quote.commentId as string);
      return;
    }
    // 能定位到源文就跳过去；定位不到（压缩/改写/未挂载）才原地展开引文兜底。
    if (!open && revealQuoteSource(quote.anchor)) return;
    setOpen((o) => !o);
  };
  return (
    <div className={streamStyles.userTextWrap}>
      {actions}
      <div className={streamStyles.userQuoteCard}>
        <button
          type="button"
          className={streamStyles.userQuoteLabel}
          aria-expanded={linked ? undefined : open}
          title={linked
            ? (quote.comment ? `${t("跳到评论")} · ${quote.comment}` : t("跳到评论"))
            : (open ? t("收起引文") : t("查看被引用的前文"))}
          onClick={onLabel}
        >
          <span className={streamStyles.userQuoteTag}>{t("引用前文")}</span>
          <span className={streamStyles.userQuoteSnippet}>{quoteSnippet(quote.text)}</span>
        </button>
        {!linked && open && <div className={streamStyles.userQuoteSrc}>{quote.text}</div>}
        {!linked && <div className={streamStyles.userQuoteComment}>{quote.comment}</div>}
      </div>
    </div>
  );
}

// opencode 式折叠组：连续的思考+工具（无正文隔断）收成一行按工具名分桶的计数（“3 execs, 2 reads, 5 thoughts”），默认收起。
// 组内严格保序：按到达顺序穿插渲染，工具逐条平铺（无内层折叠），单工具组展开即看输出。

export function RunGroupView({ seq, threadId }: { seq: GroupSeqItem[]; threadId?: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [stuck, setStuck] = useState(false);
  const headRef = useRef<HTMLButtonElement>(null);
  const keepHeadVisibleRef = useRef(false);
  const summary = groupTitle(seq);
  // 组内有失败工具时整行标红（与 ToolRunView failed 口径一致），不展开也能看出本组有错。
  const failed = seq.some((s) => s.t === "tool" && s.item.isErr);

  // 吸顶态只用于外观（贴顶时去圆角 + 下缘分隔线）；sticky 本身由 CSS 负责，约束在本组盒内。
  useEffect(() => {
    if (!open) return;
    const head = headRef.current;
    const scroller = head?.closest(`.${streamStyles.scroll}`) as HTMLElement | null;
    if (!head || !scroller) return;
    const check = () => setStuck(head.getBoundingClientRect().top <= scroller.getBoundingClientRect().top + 1);
    check();
    scroller.addEventListener("scroll", check, { passive: true });
    window.addEventListener("resize", check);
    return () => {
      scroller.removeEventListener("scroll", check);
      window.removeEventListener("resize", check);
    };
  }, [open]);

  // 从吸顶态收起时组高骤减，标题会退回已滚出视口上沿的原位；布局阶段补回等额滚动量，
  // 让收起后的组标题停在原来的视觉位置，不发生视角跳走。
  useLayoutEffect(() => {
    if (open || !keepHeadVisibleRef.current) return;
    keepHeadVisibleRef.current = false;
    const head = headRef.current;
    const scroller = head?.closest(`.${streamStyles.scroll}`) as HTMLElement | null;
    if (!head || !scroller) return;
    const delta = head.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    if (delta < 0) scroller.scrollTop += delta;
  }, [open]);

  const toggle = () => {
    if (open) {
      const head = headRef.current;
      const scroller = head?.closest(`.${streamStyles.scroll}`) as HTMLElement | null;
      // 只有确实吸在滚动区顶部才补滚；普通位置收起维持原滚动位置。
      if (head && scroller && head.getBoundingClientRect().top <= scroller.getBoundingClientRect().top + 1) {
        keepHeadVisibleRef.current = true;
      }
    }
    setOpen((o) => !o);
  };

  // 组内按原顺序渲染：思考即原单卡，工具逐条平铺（组展开即见各行，点行看输出）。
  const body: ReactNode[] = groupBody(seq).map((s) =>
    s.t === "thought" ? (
      <ReasoningDetails key={s.key} text={s.text} />
    ) : (
      <ToolItemView key={s.key} it={s.item} threadId={threadId} defaultOpen={s.defaultOpen} />
    ),
  );
  // 头部与 ToolRunView 同形：箭头 + 摘要 + 条数徽章（右侧对齐），标题措辞同口径。
  return (
    <div className={`${streamStyles.toolrun} ${streamStyles.toolrunGroup}${open ? ` ${streamStyles.isOpen}` : ""}${failed ? ` ${streamStyles.failed}` : ""}`}>
      <button
        ref={headRef}
        className={`${streamStyles.toolrunHead}${open && stuck ? ` ${streamStyles.isStuck}` : ""}`}
        aria-expanded={open}
        onClick={toggle}
        title={open ? t("折叠工具输出") : t("展开工具输出")}
      >
        <span className={streamStyles.toolrunChev}><Icon name={open ? "chevron-down" : "chevron-right"} size={12} /></span>
        <span className={streamStyles.toolrunSummary}>{summary}</span>
        <span className={`${ui.badge} ${ui.isNeutral} ${streamStyles.toolrunCount}`}>{seq.length}</span>
      </button>
      {open && <div className={streamStyles.toolrunBody}>{body}</div>}
    </div>
  );
}

// 压缩落档案：插在压缩切分点的特殊块。header 常显（模式+条数+时间），
// 摘要/本地归档说明默认收起、点开展示；snapshot 无摘要，只展示归档路径。
export function CompactHistoryCard({
  mode,
  before,
  after,
  at,
  snapshotPath,
  archivePath,
  frames,
  omittedChars,
  text,
}: {
  mode: "local" | "auto" | "soft" | "snapshot";
  before?: number;
  after?: number;
  at?: string;
  snapshotPath?: string;
  archivePath?: string;
  frames?: number;
  omittedChars?: number;
  text: string;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const modeLabel = mode === "snapshot" ? t("手动快照") : mode === "soft" ? t("手动摘要") : mode === "local" ? t("本地归档") : t("自动");
  const count = before !== undefined && after !== undefined ? t(" · {before}→{after} 条", { before, after }) : "";
  const time = formatTimeLong(at);
  const hasSummary = text.trim() !== "";
  return (
    <div className={streamStyles.compactHistory}>
      <button
        className={streamStyles.compactHistoryHead}
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={snapshotPath ?? archivePath ?? (hasSummary ? text.slice(0, 200) : t("上下文压缩"))}
      >
        <span className={streamStyles.compactHistoryDot} />
        <span className={streamStyles.compactHistorySummary}>
          {t("上下文压缩 · {modeLabel}{count}", { modeLabel, count })}
          {time !== "" ? (
            <>
              {" · "}
              <time dateTime={at}>{time}</time>
            </>
          ) : null}
        </span>
        <span className={streamStyles.compactHistoryChev}><Icon name={open ? "chevron-down" : "chevron-right"} size={12} /></span>
      </button>
      {open && (
        <div className={streamStyles.compactHistoryBody}>
          {mode === "snapshot" ? (
            <div className={streamStyles.compactHistorySnapshot}>
              {snapshotPath ? (
                <>
                  {t("原始 {before} 条消息已归档，快照无摘要、模型只保留尾部继续对话：", { before: before ?? t("前序") })}
                  <span className={streamStyles.compactHistoryPath}>{snapshotPath}</span>
                </>
              ) : (
                t("原始 {before} 条消息已归档，快照无摘要、模型只保留尾部继续对话。", { before: before ?? t("前序") })
              )}
            </div>
          ) : mode === "local" || archivePath ? (
            <div className={streamStyles.compactHistorySnapshot}>
              {hasSummary ? <>{t("{text}。", { text })}</> : t("历史已本地归档（无 LLM），近期尾部原样保留。")}
              {frames !== undefined ? " " + t("本地图像帧 {frames} 个。", { frames }) : ""}
              {omittedChars !== undefined && omittedChars > 0 ? " " + t("显式省略 {omittedChars} 字符。", { omittedChars }) : ""}
              {archivePath ? (
                <>
                  {" "}{t("归档：")}<span className={streamStyles.compactHistoryPath}>{archivePath}</span>
                </>
              ) : null}
            </div>
          ) : hasSummary ? (
            <div className={streamStyles.mdBody}>
              <MemoMarkdown source={text} />
            </div>
          ) : (
            <div className={streamStyles.compactHistorySnapshot}>{t("(空摘要)")}</div>
          )}
        </div>
      )}
    </div>
  );
}
