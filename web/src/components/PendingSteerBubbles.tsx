// 排队中的转向气泡：与 SegView 的正式 user 发言共用 .user-turn 色带与块渲染组件，
// 仅多一枚绝对定位的「排队中」角标——drain 落盘后原位换成正式消息，视觉不跳。
// 绝不塞进 ThreadHistory：ThreadHistory 只读 messages，队列项由本组件在 LiveMarkdown 之后渲染。
import { attachmentUrl } from "../api/client";
import type { Message } from "../types";
import { UserQuoteCard, UserTextBlock } from "./BlockPieces";
import { mergeConsecutiveTextBlocks } from "./SegView";
import { ZoomableImage } from "./ImageLightbox";
import { useT } from "../i18n";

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
        return (
          <div className="user-turn is-pending" key={`${m.At ?? "at"}-${i}`} aria-label={t("排队中的转向消息")}>
            <span className="badge is-neutral pending-steer-badge">{t("排队中")}</span>
            {mergeConsecutiveTextBlocks(
              blocks,
              blocks.map((_, j) => `p${i}-${j}`),
            ).map(({ block: b, key: k }) => {
              if (b.Quote) return <UserQuoteCard key={k} quote={b.Quote} />;
              if (b.Kind === "image") {
                const attId = (b.Name || "").trim();
                if (!attId) return null;
                return (
                  <div className="user-images" key={k}>
                    <ZoomableImage
                      className="user-thumb"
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
