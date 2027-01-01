// 逐段 memo 只做默认浅比较，不写自定义比较器：全量刷新时后端解析的消息对象全是新引用，逐字段深比既贵又必然未命中，逐块解析成本已由 MemoMarkdown 按值冻结承担。
import { Icon } from "./icons";
import { memo, useId, useState, type ReactNode } from "react";
import type { Block, Message, PendingAsk, Status, Thread } from "../types";
import { attachmentUrl } from "../api/client";
import { ToolRunView, spawnTaskText } from "./toolrun";
import { planSeg } from "./segPlan";
import { blockSig, dedupeKey } from "../utils/streamKeys";
import { parseDoneBody, parseDoneLabel } from "../utils/doneLabel";
import type { SegRange } from "../utils/segSplit";
import { log } from "../log";
import { CompactHistoryCard, RunGroupView, UserQuoteCard, UserTextBlock } from "./BlockPieces";
import { AskCard } from "./AskCard";
import { ReasoningDetails } from "./ReasoningDetails";
import { formatTimeShort } from "../utils/time";
import { ThreadIcon } from "./ThreadIcon";
import { MemoMarkdown } from "./markdownParts";
import { ZoomableImage } from "./ImageLightbox";
import MsgActions from "./MsgActions";
import { rememberEntryCard } from "../hooks/useScrollMemory";
import { useT } from "../i18n";
import ui from "./ui.module.css";
import streamStyles from "./stream.module.css";

// 静态键表：状态修饰类必须逐键引用 module 导出，不能模板拼接（check-css 无法对账哈希键）。
const STATUS_DOT: Partial<Record<Status, string>> = {
  succeeded: streamStyles.statusSucceeded,
  failed: streamStyles.statusFailed,
  pending: streamStyles.statusPending,
  paused: streamStyles.statusPaused,
  suspended: streamStyles.statusSuspended,
};

// 轮末小结小注：跟现有 card 风格一致但更低调，纯文本无 markdown 解析（后端保证无 markdown）。
function RecapNote({ text }: { text: string }) {
  const t = useT();
  return (
    <div className={streamStyles.recapNote}>
      <span className={streamStyles.recapNoteLabel}>{t("本轮小结")}</span>
      <span className={streamStyles.recapNoteText}>{text}</span>
    </div>
  );
}

// 可展开卡共用正文：全文 pre-wrap + 限高滚动（样式 .card-expand-body），
// 长指令/长回报不把文档流撑爆，也不截断丢字。
function ExpandableCardBody({ text, id }: { text: string; id?: string }) {
  const t = useT();
  return (
    <div className={streamStyles.cardExpandBody} id={id} tabIndex={0} role="region" aria-label={t("展开内容")}>
      {text}
    </div>
  );
}

// dispatch 卡（SubThread 首段）：Master 写的派发指令默认单行省略，点标题展开全文。
// 恒给展开钮、不按字数分静态分支：折叠态是否被 ellipsis 截断取决于视口宽与字宽（窄屏几十字即截断），
// 字符阈值判断不了，各端统一留一个可靠展开出口，短指令展开只是原样多行呈现、无害。
function DispatchCardView({ src, text }: { src: string; text: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const bodyId = useId().replace(/:/g, "");
  const full = text.trim();
  return (
    <div className={`${ui.card} ${streamStyles.dispatchCard}`}>
      <button
        type="button"
        className={streamStyles.cardExpandHead}
        aria-expanded={open}
        aria-controls={bodyId}
        aria-label={open ? t("收起父 Thread 指令") : t("展开父 Thread 指令全文")}
        title={open ? t("收起父 Thread 指令") : t("展开父 Thread 指令全文")}
        onClick={() => setOpen((v) => !v)}
      >
        <span className={ui.cardTitle}>{t("来自父 Thread 指令（{src}）", { src })}</span>
        <span className={streamStyles.subthreadChev} aria-hidden="true">
          <Icon name={open ? "chevron-down" : "chevron-right"} size={12} />
        </span>
      </button>
      {open ? <ExpandableCardBody id={bodyId} text={full} /> : <div className={streamStyles.subthreadText}>{full}</div>}
    </div>
  );
}

// done 卡（Master 侧子终态回报/后台命令终态）：默认首行 + 「查看回报」就地展开全文（body 已剥 wake 模板）；
// 行整体不再是跳转钮（展开钮与跳转同行会嵌套），点左侧标签仍进该 SubThread 看 Diff/过程。
// 导出给 PendingSteerBubbles 复用：排队中的后台命令 done 与落盘后同一张卡，视觉不跳。
export function DoneCardView({
  label,
  ok,
  body,
  targetId,
  hostThreadId,
  onOpenThread,
}: {
  label: string;
  ok: boolean | null;
  body: string;
  targetId: string;
  hostThreadId: string;
  onOpenThread: (id: string) => void;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const bodyId = useId().replace(/:/g, "");
  const expandable = body.trim() !== "";
  return (
    <div className={ui.card} id={targetId ? `done-${targetId}` : undefined}>
      <div className={streamStyles.doneLine}>
        <button
          type="button"
          className={`${ui.btn} ${streamStyles.cardOpenBtn}`}
          title={targetId ? t("打开 {label}", { label }) : label}
          disabled={!targetId}
          onClick={() => {
            if (targetId) {
              rememberEntryCard(hostThreadId, targetId, "done");
              onOpenThread(targetId);
            }
          }}
        >
          <span
            className={`${streamStyles.dot} ${ok === true ? streamStyles.statusSucceeded : ok === false ? streamStyles.statusFailed : streamStyles.statusPending}`}
          />
          <span className={streamStyles.doneText}>{label}</span>
          {targetId ? (
            <span className={streamStyles.subthreadChev} aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
          ) : null}
        </button>
        {ok === false ? (
          <span className={`${ui.badge} ${ui.isDanger}`}>{t("已失败")}</span>
        ) : ok === true ? (
          <span className={`${ui.badge} ${ui.isOk}`}>{t("已完成")}</span>
        ) : (
          <span className={`${ui.badge} ${ui.isNeutral}`}>{t("状态未知")}</span>
        )}
        {expandable && (
          <button
            type="button"
            className={streamStyles.cardExpandToggle}
            aria-expanded={open}
            aria-controls={bodyId}
            title={open ? t("收起回报全文") : t("展开 SubThread 回报全文")}
            onClick={() => setOpen((v) => !v)}
          >
            {open ? t("收起") : t("查看回报")}
          </button>
        )}
      </div>
      {open && expandable && <ExpandableCardBody id={bodyId} text={body.trim()} />}
    </div>
  );
}

// spawn 卡（Master 侧派发点）：行内进子钮 + 「查看指令」展开 Master 写的 task 全文；
// task 解析不出（半截/缺失）不渲染展开钮，created 信息不丢。
function SpawnCardView({
  subthreadId,
  hostThreadId,
  title,
  kind,
  status,
  task,
  onOpenThread,
}: {
  subthreadId: string;
  hostThreadId: string;
  title: string;
  kind?: string;
  status: Status;
  task: string | null;
  onOpenThread: () => void;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const bodyId = useId().replace(/:/g, "");
  const expandable = !!task?.trim();
  return (
    <div className={ui.card} id={`spawn-${subthreadId}`}>
      <div className={streamStyles.subthreadRow}>
        <button
          type="button"
          className={`${ui.btn} ${streamStyles.cardOpenBtn}`}
          onClick={() => {
            rememberEntryCard(hostThreadId, subthreadId, "spawn");
            onOpenThread();
          }}
          title={t("打开该 SubThread")}
        >
          <span className={`${streamStyles.dot} ${STATUS_DOT[status] ?? ""}`} role="img" aria-label={status}>
            <ThreadIcon status={status} />
          </span>
          <span className={streamStyles.subthreadText}>
            SubThread created: <b>{title}</b>
            {kind && <span className={streamStyles.subthreadKind}> ({kind})</span>}
          </span>
          {status === "failed" || status === "cancelled" ? (
            <span className={`${ui.badge} ${ui.isDanger}`}>{t("已失败")}</span>
          ) : status === "succeeded" ? (
            <span className={`${ui.badge} ${ui.isOk}`}>{t("已完成")}</span>
          ) : status === "running" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("运行中")}</span>
          ) : status === "pending" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("待启动")}</span>
          ) : status === "interrupted" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已中断")}</span>
          ) : status === "paused" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已暂停")}</span>
          ) : status === "suspended" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已挂起")}</span>
          ) : status === "archived" ? (
            <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已归档")}</span>
          ) : null}
          <span className={streamStyles.subthreadChev} aria-hidden="true"><Icon name="chevron-right" size={14} /></span>
        </button>
        {expandable && (
          <button
            type="button"
            className={streamStyles.cardExpandToggle}
            aria-expanded={open}
            aria-controls={bodyId}
            title={open ? t("收起派发指令") : t("展开 Master 派发给该 SubThread 的指令全文")}
            onClick={() => setOpen((v) => !v)}
          >
            {open ? t("收起") : t("查看指令")}
          </button>
        )}
      </div>
      {open && expandable && <ExpandableCardBody id={bodyId} text={task!.trim()} />}
    </div>
  );
}

// 同轮连续 text 块合并：尾输入按段落提交（一段一 text 块），
// th_408 那种 28 个单行段落各走一个 UserTextBlock 时每个都够不着 96px，
// 整条色带再高也不折。连续文本先以 \n\n 拼成一块再进 UserTextBlock，
// 与 splitUserParts 的段落切分（\n{2,}）互逆，段内 hardBreak 的单 \n 不受影响；
// 图片/系统卡天然断开，图文混排顺序不变。纯空白 text 块按既有口径丢弃且不断开。
interface MergedUserBlock {
  block: Block;
  key: string;
}
export function mergeConsecutiveTextBlocks(blocks: Block[], keys: string[]): MergedUserBlock[] {
  const out: MergedUserBlock[] = [];
  for (let i = 0; i < blocks.length; i++) {
    const b = blocks[i];
    const k = keys[i] ?? "m" + i;
    // 引用块（Kind=text 但带 Quote 元数据）不参与合并：并进相邻文本块会把 Quote 元数据吃掉，
    // 历史里就退化成一段裸文本，高亮锚也丢了。
    if (b.Kind === "text" && !b.Quote) {
      if (!b.Text.trim()) continue;
      const prev = out[out.length - 1];
      if (prev && prev.block.Kind === "text" && !prev.block.Quote) {
        prev.block = { ...prev.block, Text: prev.block.Text + "\n\n" + b.Text };
        continue;
      }
      out.push({ block: { ...b }, key: k });
      continue;
    }
    out.push({ block: b, key: k });
  }
  return out;
}

// 窗口化后 IO 引起的挂载集合变化会让 ThreadHistory 重渲染；逐段浅比较可让在场段的 React 树整棵跳过，
// 只有真的全量刷新（messages 换新引用）才重跑段内解析。
// 段根 <section className="seg" id="seg-..."> 由外层 SegShell 常驻持有（窗口化后壳必须一直在场），
// 本组件只渲染段内内容，返回 Fragment，避免挂载时出现嵌套双 .seg 与重复 id。
export const SegView = memo(function SegView({
  msgs,
  seg,
  dispatchSrc,
  threadId,
  childrenById,
  onOpenThread,
  onFork,
  recaps,
  messagesFrom = 0,
  pendingAsk,
  onAnswerAsk,
}: {
  msgs: Message[];
  seg: SegRange;
  dispatchSrc: string;
  threadId: string;
  childrenById: Map<string, Thread>;
  onOpenThread: (id: string) => void;
  /** 用户消息操作条「从此处分叉」回调：传源 Thread ID 与该用户消息在 messages 中的下标。 */
  onFork?: (threadId: string, messageIndex: number) => void;
  /** 轮末小结快照（键=全量消息下标十进制串），仅渲染落在本段范围内的小结。 */
  recaps?: Record<string, string>;
  /** 分页窗口偏移：本地下标 + messagesFrom = 全量下标（fork/recap 吃全量坐标）。 */
  messagesFrom?: number;
  /** ask_user 待答问题（后端真值）：与卡片 callId 对位的那张可答，其余卡片只读留档。 */
  pendingAsk?: PendingAsk;
  onAnswerAsk?: (askId: string, answer: { optionIndex: number } | { freeText: string }) => Promise<void>;
}) {
  const t = useT();
  const restStart = seg.start + (seg.userIdx !== null ? 1 : 0);
  const plan = planSeg(msgs, restStart, seg.end);
  // 段首时间章：取该段 user 消息的落盘时间（缺时间则整段不显，不编时间）。
  const segAt = seg.userIdx !== null ? msgs[seg.userIdx]?.At : undefined;
  const segTime = formatTimeShort(segAt);
  // 落在本段 [seg.start, seg.end) 的小结按下标升序贴在段尾（对应 assistant 回答下方）。
  const recapNotes = recaps
    ? Object.entries(recaps)
        .filter(([key, text]) => {
          const idx = Number(key);
          return Number.isInteger(idx) && idx >= seg.start + messagesFrom && idx < seg.end + messagesFrom && typeof text === "string" && text.trim() !== "";
        })
        .sort((a, b) => Number(a[0]) - Number(b[0]))
    : [];

  // 段首块位置 key 同样怕下标平移串位：先按内容签名算表，同签名块以块内次序消歧再进 map 取用。
  const userBlocks = seg.userIdx !== null ? (msgs[seg.userIdx].Blocks ?? []) : [];
  const userBlockSeen = new Map<string, number>();
  const userBlockKeys = userBlocks.map((b) => dedupeKey(blockSig(b), userBlockSeen));

  // 段首 user 节点：发言块（text/image）连成一条 .user-turn 色带，让"这轮是你说的"一眼可分。
  // dispatch/done/compact 是系统卡不是发言——遇到即闭合色带、卡各自独立，否则派发指令卡会被染成用户发言。
  const userNodes: ReactNode[] = [];
  if (seg.userIdx !== null) {
    const idx = seg.userIdx;
    // 该段只有这一条用户发言：分叉入口只挂首个发言块，避免多块用户消息出多个重复按钮。
    let forkAttached = false;
    const takeFork = (): (() => void) | undefined => {
      if (!onFork || forkAttached) return undefined;
      forkAttached = true;
      return () => onFork(threadId, idx + messagesFrom);
    };
    let band: ReactNode[] = [];
    let bandKey = "";
    const flushBand = () => {
      if (band.length === 0) return;
      userNodes.push(
        <div className={streamStyles.userTurn} key={`turn-${bandKey}`}>
          {band}
        </div>,
      );
      band = [];
    };
    // 连续 text 块已在上游拼成一块（见 mergeConsecutiveTextBlocks），此处逐项成卡即可。
    mergeConsecutiveTextBlocks(userBlocks, userBlockKeys).forEach(({ block: b, key: k }) => {
      if (b.Kind === "compact") {
        flushBand();
        userNodes.push(
          <CompactHistoryCard
            key={k}
            mode={b.Compact?.mode ?? "auto"}
            before={b.Compact?.before}
            after={b.Compact?.after}
            at={b.Compact?.at}
            snapshotPath={b.Compact?.snapshotPath}
            archivePath={b.Compact?.archivePath}
            frames={b.Compact?.frames}
            omittedChars={b.Compact?.omittedChars}
            text={b.Text ?? ""}
          />,
        );
        return;
      }
      if (b.Kind === "dispatch") {
        if (!b.Text.trim()) return;
        flushBand();
        userNodes.push(<DispatchCardView key={k} src={dispatchSrc} text={b.Text} />);
        return;
      }
      if ((b.Kind as string) === "done") {
        const parsed = parseDoneLabel(b.Text ?? "");
        // 后台 exec 的 done（Args=="exec"）是本 Thread 回调不是子 Thread，无处可跳：不触发导航。
        const targetId = b.Args === "exec" ? "" : (b.Name || parsed.id || "").trim();
        if (!parsed.label.trim() && !targetId) return;
        flushBand();
        userNodes.push(
          <DoneCardView
            key={k}
            label={parsed.label}
            ok={parsed.ok}
            body={parseDoneBody(b.Text ?? "")}
            targetId={targetId}
            hostThreadId={threadId}
            onOpenThread={onOpenThread}
          />,
        );
        return;
      }
      // 引用块（Kind=text 带 Quote）：整块渲染成引用卡片（引文 + 评论），不进纯文本口径。
      if (b.Quote) {
        if (band.length === 0) bandKey = k;
        band.push(<UserQuoteCard key={k} quote={b.Quote} actions={<MsgActions threadId={threadId} text={b.Text} onFork={takeFork()} />} />);
        return;
      }
      if (b.Kind !== "text" || !b.Text.trim()) {
        // 图片附件引用：后端 image 块只写 Name=attID、Args=mime（见 domain.Block），src 回读附件二进制。
        if (b.Kind === "image") {
          const attId = (b.Name || "").trim();
          if (!attId) return;
          const src = attachmentUrl(threadId, attId);
          const alt = (b.Text || attId).trim() || attId;
          if (band.length === 0) bandKey = k;
          const fork = takeFork();
          band.push(
            <div className={streamStyles.userTextWrap} key={k}>
              {fork && <MsgActions threadId={threadId} text="" onFork={fork} />}
              <div className={streamStyles.userImages}>
                <ZoomableImage className={streamStyles.userThumb} src={src} alt={alt} loading="lazy" />
              </div>
            </div>,
          );
          return;
        }
        if (b.Text.trim()) {
          log.warn(
            "blockstream.unknown_user_block_kind",
            `段首 user 块 Kind 未识别，跳过 thread=${threadId} kind=${b.Kind} len=${b.Text.length}`,
          );
        }
        return;
      }
      if (band.length === 0) bandKey = k;
      // 操作条走 actions 插槽而不是塞进 UserTextBlock 内部：组件不绑死用户块，助手正文共用同一份 MsgActions。
      // blockKey 落到 .user-text 的 data-block：引用块的高亮锚要按块精确定位源文（见 quoteAnchor.ts）。
      band.push(<UserTextBlock key={k} blockKey={k} text={b.Text} actions={<MsgActions threadId={threadId} text={b.Text} onFork={takeFork()} />} />);
    });
    flushBand();
  }

  return (
    <>
      {segTime && (
        <div className={streamStyles.segTime}>
          <time dateTime={segAt}>{segTime}</time>
        </div>
      )}
      {/* 段首 user：发言块已成色带（见 userNodes），系统卡按原顺序插在色带之间。 */}
      {userNodes}

      {/* 段内正文：渲染计划由 planSeg 按正文隔断分组（正文/分组/spawn/压缩），spawn 卡保持调用处内联。 */}
      {plan.map((item) => {
        if (item.t === "compact") {
          return (
            <CompactHistoryCard
              key={item.key}
              mode={item.mode}
              before={item.before}
              after={item.after}
              at={item.at}
              snapshotPath={item.snapshotPath}
              archivePath={item.archivePath}
              frames={item.frames}
              omittedChars={item.omittedChars}
              text={item.text}
            />
          );
        }
        if (item.t === "text") {
          // .md-body-wrap 是纯定位壳（同 .code-block-wrap 口径）：操作条浮在它右上角，.md-body 排版规则不动。
          return (
            <div className={streamStyles.mdBodyWrap} key={item.key}>
              <MsgActions threadId={threadId} text={item.text} label={t("助手回答")} />
              {/* data-block=plan item key：引用块高亮锚按块精确定位源文（见 quoteAnchor.ts）。 */}
              <div className={streamStyles.mdBody} data-block={item.key}>
                <MemoMarkdown source={item.text} />
              </div>
            </div>
          );
        }
        if (item.t === "group") {
          const gkey = `g-${item.key.replace(/[^a-zA-Z0-9_-]/g, "")}`;
          if (item.seq.length === 1 && item.seq[0].t === "thought") {
            // 单条思考免套娃，保持原单卡。
            const t = item.seq[0] as { t: "thought"; text: string; key: string };
            return (
              <div key={gkey}>
                <ReasoningDetails text={t.text} />
              </div>
            );
          }
          return <RunGroupView key={gkey} seq={[...item.seq]} threadId={threadId} />;
        }
        if (item.t === "spawn") {
          if (item.subthreadId) {
            const sid = item.subthreadId;
            const child = childrenById.get(sid);
            return (
              <SpawnCardView
                key={item.key}
                subthreadId={sid}
                hostThreadId={threadId}
                title={child?.title ?? item.title ?? ""}
                kind={child?.kind}
                status={child?.status ?? "pending"}
                task={spawnTaskText(item.args)}
                onOpenThread={() => onOpenThread(sid)}
              />
            );
          }
          // spawn 结果无法解析时回退为普通单调用卡，保持不丢信息；无结果时映射为 pending 待结果态。
          return (
            <ToolRunView
              key={item.key}
              summary={`$ ${item.name}`}
              threadId={threadId}
              items={[{ name: item.name, args: item.args, output: item.resultText ?? "(no result)", isErr: item.resultIsErr, pending: item.resultText === null }]}
            />
          );
        }
        if (item.t === "ask") {
          return <AskCard key={item.key} item={item} pendingAsk={pendingAsk} onAnswer={onAnswerAsk} />;
        }
        // 新变体必须在此显式处理，禁止回退裸文本。
        return null;
      })}
      {recapNotes.map(([key, text]) => (
        <RecapNote key={`recap-${key}`} text={text} />
      ))}
    </>
  );
});
