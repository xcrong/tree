// 排队中的转向气泡：与 SegView 的正式 user 发言共用 .user-turn 色带与块渲染组件，
// 仅多一枚绝对定位的「排队中」角标——drain 落盘后原位换成正式消息，视觉不跳。
// 绝不塞进 ThreadHistory：ThreadHistory 只读 messages，队列项由本组件在 LiveMarkdown 之后渲染。
// 后台命令 done 块也经本队列（steer 口径）：它是系统卡不是发言，不套 user-turn 色带，
// 直接复用 SegView 的 DoneCardView（落盘后同一张卡，视觉不跳）。
import { Fragment } from "react";
import { attachmentUrl } from "../api/client";
import type { Message } from "../types";
import { UserQuoteCard, UserTextBlock } from "./BlockPieces";
import { DoneCardView, mergeConsecutiveTextBlocks } from "./SegView";
import { ZoomableImage } from "./ImageLightbox";
import { parseDoneBody, parseDoneLabel } from "../utils/doneLabel";
import { useT } from "../i18n";
import ui from "./ui.module.css";
import streamStyles from "./stream.module.css";

export default function PendingSteerBubbles({
  threadId,
  pending,
}: {
  threadId: string;
  pending?: Message[];
}) {
  const t = useT();
  if (!pending || pending.length === 0) return null;
  return (
    <>
      {pending.map((m, i) => {
        const blocks = m.Blocks ?? [];
        if (blocks.length > 0 && blocks.every((b) => b.Kind === "done")) {
          return (
            <Fragment key={`${m.At ?? "at"}-${i}`}>
              {blocks.map((b, j) => {
                const parsed = parseDoneLabel(b.Text ?? "");
                // 后台 exec 的 done（Args=="exec"）无处可跳：不触发导航（与 SegView 同口径）。
                const targetId = b.Args === "exec" ? "" : (b.Name || parsed.id || "").trim();
                if (!parsed.label.trim() && !targetId) return null;
                return (
                  <DoneCardView
                    key={`p${i}-${j}`}
                    label={parsed.label}
                    ok={parsed.ok}
                    body={parseDoneBody(b.Text ?? "")}
                    targetId={targetId}
                    hostThreadId={threadId}
                    onOpenThread={() => {}}
                  />
                );
              })}
            </Fragment>
          );
        }
        return (
          <div className={`${streamStyles.userTurn} ${streamStyles.isPending}`} key={`${m.At ?? "at"}-${i}`} aria-label={t("排队中的转向消息")}>
            <span className={`${ui.badge} ${ui.isNeutral} ${streamStyles.pendingSteerBadge}`}>{t("排队中")}</span>
            {mergeConsecutiveTextBlocks(
              blocks,
              blocks.map((_, j) => `p${i}-${j}`),
            ).map(({ block: b, key: k }) => {
              if (b.Quote) return <UserQuoteCard key={k} quote={b.Quote} />;
              if (b.Kind === "image") {
                const attId = (b.Name || "").trim();
                if (!attId) return null;
                return (
                  <div className={streamStyles.userImages} key={k}>
                    <ZoomableImage
                      className={streamStyles.userThumb}
                      src={attachmentUrl(threadId, attId)}
                      alt={(b.Text || attId).trim() || attId}
                      loading="lazy"
                    />
                  </div>
                );
              }
              if (b.Kind === "text" && b.Text.trim()) return <UserTextBlock key={k} text={b.Text} />;
              return null;
            })}
          </div>
        );
      })}
    </>
  );
}
