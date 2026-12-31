import { useState } from "react";
import { Icon } from "./icons";
import type { PendingAsk } from "../types";
import { parseAskResult, type SegPlanItem } from "./segPlan";
import { useT } from "../i18n";
import { log } from "../log";
import ui from "./ui.module.css";
import streamStyles from "./stream.module.css";

// ask_user 问题卡（文档流原位渲染，非聊天气泡）：问题 + 选项钮 + 可选自由输入。
// 状态口径（与后端状态机一一对应，卡片永远留在调用处，线性时间流不挪位）：
// - 待答：无 toolresult 且 thread.pendingAsk.toolCallId 对位本卡 → 可点选/自由输入；
//   问题与选项以 pendingAsk 后端真值为准（刷新后靠全量快照 pendingAsk 原样恢复可答）。
// - 等待同步：无 toolresult 但 pendingAsk 未对位（ask_changed 尚未到达/历史悬空）→ 选项禁用，
//   不许对着一个后端可能已作废的问题乱点；快照/SSE 收敛后自动转待答或已答。
// - 已答：toolresult 为点选/自由输入 JSON → 选中项高亮（或显自由文本），其余选项禁用留档。
// - 已作废：toolresult void（用户没答直接发新消息）/ IsErr（中断收尾）→ 状态行说明，选项禁用。
// 回答提交只调 onAnswer（App/BlockStream 落后端）；成功后不本地改状态，等 ask_changed +
// tool_finished 经 SSE/快照收敛——后端是唯一真相，本地乐观翻转会与作废竞态打架。
type AskItem = Extract<SegPlanItem, { t: "ask" }>;

export function AskCard({
  item,
  pendingAsk,
  onAnswer,
}: {
  item: AskItem;
  pendingAsk?: PendingAsk;
  onAnswer?: (askId: string, answer: { optionIndex: number } | { freeText: string }) => Promise<void>;
}) {
  const t = useT();
  const [freeText, setFreeText] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const live = item.resultText === null && pendingAsk !== undefined && pendingAsk.toolCallId === item.callId;
  const question = live ? pendingAsk.question : item.question;
  const options = live ? pendingAsk.options : item.options;
  const allowFreeText = live ? pendingAsk.allowFreeText === true : item.allowFreeText;
  const outcome = item.resultText !== null && !item.resultIsErr ? parseAskResult(item.resultText) : null;

  const submit = (answer: { optionIndex: number } | { freeText: string }) => {
    if (!live || !onAnswer || submitting) return;
    setSubmitting(true);
    setError("");
    onAnswer(pendingAsk.id, answer)
      .catch((err: unknown) => {
        // 409（问题已被作废/抢答）等失败：原文展示，卡片状态等快照收敛，不本地猜。
        log.warn("ask.answer_failed", `回答 ask_user 失败 askId=${pendingAsk.id}`, err);
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => setSubmitting(false));
  };

  const statusBadge =
    item.resultText === null ? (
      live ? (
        <span className={`${ui.badge} ${streamStyles.askBadgeWaiting}`}>{t("等你决策")}</span>
      ) : (
        <span className={`${ui.badge} ${ui.isNeutral}`}>{t("等待回答…")}</span>
      )
    ) : item.resultIsErr ? (
      <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已中断，未作答")}</span>
    ) : outcome?.kind === "void" ? (
      <span className={`${ui.badge} ${ui.isNeutral}`}>{t("已作废")}</span>
    ) : outcome ? (
      <span className={`${ui.badge} ${ui.isOk}`}>{t("已回答")}</span>
    ) : (
      <span className={`${ui.badge} ${ui.isDanger}`}>{t("提问失败")}</span>
    );

  return (
    <div className={`${ui.card} ${streamStyles.askCard}${live ? ` ${streamStyles.askCardLive}` : ""}`}>
      <div className={streamStyles.askHead}>
        <span className={streamStyles.askQuestion}>{question || t("（问题内容缺失）")}</span>
        {statusBadge}
      </div>
      {options.length > 0 && (
        <div className={streamStyles.askOptions}>
          {options.map((opt, i) => {
            const picked = outcome?.kind === "picked" && outcome.optionIndex === i;
            return (
              <button
                key={`${i}-${opt.label}`}
                type="button"
                className={`${streamStyles.askOption}${picked ? ` ${streamStyles.askOptionPicked}` : ""}`}
                disabled={!live || submitting}
                aria-pressed={picked}
                onClick={() => submit({ optionIndex: i })}
              >
                <span className={streamStyles.askOptionLabel}>
                  {picked ? <Icon name="check" size={14} /> : null} 
                  {opt.label}
                </span>
                {opt.description && <span className={streamStyles.askOptionDesc}>{opt.description}</span>}
              </button>
            );
          })}
        </div>
      )}
      {outcome?.kind === "freeText" && (
        <div className={streamStyles.askAnswerText}>{t("你的回答：{answer}", { answer: outcome.answer })}</div>
      )}
      {outcome?.kind === "void" && (
        <div className={streamStyles.askNote}>{t("你没有回答这个问题，而是发了新消息，问题已作废。")}</div>
      )}
      {item.resultText !== null && item.resultIsErr && (
        <div className={streamStyles.askNote}>{item.resultText}</div>
      )}
      {item.resultText !== null && !item.resultIsErr && outcome === null && (
        <div className={streamStyles.askNote}>{item.resultText}</div>
      )}
      {live && allowFreeText && (
        <div className={streamStyles.askFreeRow}>
          <input
            className={streamStyles.askFreeInput}
            type="text"
            value={freeText}
            disabled={submitting}
            placeholder={t("或者直接输入你的回答")}
            aria-label={t("或者直接输入你的回答")}
            onChange={(e) => setFreeText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && freeText.trim() !== "") submit({ freeText: freeText.trim() });
            }}
          />
          <button
            type="button"
            className={`${ui.btn} ${streamStyles.askFreeSubmit}`}
            disabled={submitting || freeText.trim() === ""}
            onClick={() => submit({ freeText: freeText.trim() })}
          >
            {submitting ? t("提交中…") : t("回答")}
          </button>
        </div>
      )}
      {live && submitting && !allowFreeText && <div className={streamStyles.askNote}>{t("提交中…")}</div>}
      {error && (
        <div className={streamStyles.askError} role="alert">
          {error}
        </div>
      )}
    </div>
  );
}
