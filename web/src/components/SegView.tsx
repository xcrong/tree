// 不加 per-seg memo：全量刷新时后端解析的消息对象全是新引用，逐段引用比较必然未命中，与整树 memo 等价，逐块解析成本已由 MemoMarkdown 按值冻结承担，逐段 memo 无增益、徒增比较器复杂度。
import type { Message, Thread } from "../types";
import { attachmentUrl } from "../api/client";
import { ToolRunView } from "./toolrun";
import { planSeg } from "./segPlan";
import { blockSig, dedupeKey } from "../utils/streamKeys";
import { parseDoneLabel } from "../utils/doneLabel";
import type { SegRange } from "../utils/segSplit";
import { log } from "../log";
import { CompactHistoryCard, RunGroupView, UserTextBlock, formatMsgTime } from "./BlockPieces";
import { ThreadIcon } from "./ThreadIcon";
import { MemoMarkdown } from "./markdownParts";

export function SegView({
  msgs,
  seg,
  segKeyStr,
  dispatchSrc,
  threadId,
  childrenById,
  onOpenThread,
}: {
  msgs: Message[];
  seg: SegRange;
  segKeyStr: string;
  dispatchSrc: string;
  threadId: string;
  childrenById: Map<string, Thread>;
  onOpenThread: (id: string) => void;
}) {
  const restStart = seg.start + (seg.userIdx !== null ? 1 : 0);
  const plan = planSeg(msgs, restStart, seg.end);
  // 段首时间章：取该段 user 消息的落盘时间（旧盘无章则整段不显，不编时间）。
  const segAt = seg.userIdx !== null ? msgs[seg.userIdx]?.At : undefined;
  const segTime = formatMsgTime(segAt);

  // 段首块位置 key 同样怕下标平移串位：先按内容签名算表，同签名块以块内次序消歧再进 map 取用。
  const userBlocks = seg.userIdx !== null ? (msgs[seg.userIdx].Blocks ?? []) : [];
  const userBlockSeen = new Map<string, number>();
  const userBlockKeys = userBlocks.map((b) => dedupeKey(blockSig(b), userBlockSeen));
  return (
    <section className="seg" id={seg.userIdx !== null ? `seg-${segKeyStr}` : undefined}>
      {segTime && (
        <div className="seg-time">
          <time dateTime={segAt}>{segTime}</time>
        </div>
      )}
      {/* 段首 user：dispatch/正文照常，done 内联在消息位置；压缩块走压缩卡片。 */}
      {seg.userIdx !== null &&
        (msgs[seg.userIdx].Blocks ?? []).map((b, bi) => {
          if (b.Kind === "compact") {
            return (
              <CompactHistoryCard
                key={userBlockKeys[bi]}
                mode={b.Compact?.mode ?? "auto"}
                before={b.Compact?.before}
                after={b.Compact?.after}
                at={b.Compact?.at}
                snapshotPath={b.Compact?.snapshotPath}
                text={b.Text ?? ""}
              />
            );
          }
          if (b.Kind === "dispatch") {
            if (!b.Text.trim()) return null;
            return (
              <div className="card dispatch-card" key={userBlockKeys[bi]}>
                <div className="card-title">来自父 Thread 指令（{dispatchSrc}）</div>
                <div className="subthread-text">{b.Text.trim()}</div>
              </div>
            );
          }
          if ((b.Kind as string) === "done") {
            const parsed = parseDoneLabel(b.Text ?? "");
            const targetId = (b.Name || parsed.id || "").trim();
            if (!parsed.label.trim() && !targetId) return null;
            const ok = parsed.ok === true ? true : parsed.ok === false ? false : null;
            return (
              <button
                className="card done-line"
                key={userBlockKeys[bi]}
                title={parsed.label}
                onClick={() => {
                  if (targetId) onOpenThread(targetId);
                }}
              >
                <span
                  className={`dot ${ok === true ? "status-succeeded" : ok === false ? "status-failed" : "status-pending"}`}
                />
                <span className="done-text">{parsed.label}</span>
                {ok === false ? (
                  <span className="done-state failed">已失败</span>
                ) : ok === true ? (
                  <span className="done-state ok">已完成</span>
                ) : (
                  <span className="done-state unknown">状态未知</span>
                )}
                <span className="subthread-chev">›</span>
              </button>
            );
          }
          if (b.Kind !== "text" || !b.Text.trim()) {
            // 图片附件引用：Name=attID（老盘）/ ImageID（新键归一），src 回读附件二进制。
            if (b.Kind === "image") {
              const attId = (b.ImageID || b.Name || "").trim();
              if (!attId) return null;
              const src = (b.ImageURL || "").trim() || attachmentUrl(threadId, attId);
              const alt = (b.Text || attId).trim() || attId;
              return (
                <div className="user-images" key={userBlockKeys[bi]}>
                  <img className="user-thumb" src={src} alt={alt} loading="lazy" />
                </div>
              );
            }
            if (b.Text.trim()) {
              log.warn(
                "blockstream.unknown_user_block_kind",
                `段首 user 块 Kind 未识别，跳过 thread=${threadId} kind=${b.Kind} len=${b.Text.length}`,
              );
            }
            return null;
          }
          return (
            <div key={userBlockKeys[bi]}>
              <UserTextBlock text={b.Text} />
            </div>
          );
        })}

      {/* 段内正文：渲染计划由 planSeg 按正文隔断分组（正文/分组/spawn/孤儿/压缩），spawn 卡保持调用处内联。 */}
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
              text={item.text}
            />
          );
        }
        if (item.t === "text") {
          return (
            <div className="md-body" key={item.key}>
              <MemoMarkdown source={item.text} />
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
                <details className="reasoning-block">
                  <summary className="reasoning-head">思考</summary>
                  <pre className="reasoning-body">{t.text}</pre>
                </details>
              </div>
            );
          }
          return <RunGroupView key={gkey} seq={[...item.seq]} />;
        }
        if (item.t === "spawn") {
          if (item.subthreadId) {
            const child = childrenById.get(item.subthreadId);
            return (
              <button
                className="card subthread"
                key={item.key}
                onClick={() => onOpenThread(item.subthreadId)}
                title={item.subthreadId}
              >
                <span
                  className={`dot status-${child?.status ?? "pending"}`}
                  role="img"
                  aria-label={child?.status ?? "pending"}
                >
                  <ThreadIcon status={child?.status ?? "pending"} />
                </span>
                <span className="subthread-text">
                  SubThread created: <b>{child?.title ?? item.title ?? ""}</b>
                  {child?.kind && <span className="subthread-kind"> ({child.kind})</span>}
                </span>
                {child?.status === "failed" || child?.status === "cancelled" ? (
                  <span className="done-state failed">已失败</span>
                ) : child?.status === "succeeded" ? (
                  <span className="done-state ok">已完成</span>
                ) : null}
                <span className="subthread-chev">›</span>
              </button>
            );
          }
          // spawn 结果无法解析时回退为普通单调用卡，保持不丢信息。
          return (
            <ToolRunView
              key={item.key}
              summary={`$ ${item.name}`}
              items={[{ name: item.name, args: item.args, output: item.resultText ?? "(no result)", isErr: item.resultIsErr }]}
            />
          );
        }
        return (
          <div key={item.key}>
            {item.texts.map((txt, bi) => (
              <pre className="orphan-code" key={bi}>
                {txt || "(empty)"}
              </pre>
            ))}
          </div>
        );
      })}
    </section>
  );
}
