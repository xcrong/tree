import { useCallback, useRef, useState } from "react";
import type { BtwStatus } from "../types";
import type { BtwController } from "../hooks/useBtw";
import { copyText } from "../utils/clipboard";
import { showToast } from "../utils/toast";
import { useT } from "../i18n";
import { Icon } from "./icons";
import Dialog from "./Dialog";
import { MemoMarkdown } from "./markdownParts";
import { normalizePartialMarkdown } from "./LiveMarkdown";
import PixelTree from "./PixelTree";
import ui from "./ui.module.css";
import shellStyles from "./shell.module.css";
import streamStyles from "./stream.module.css";

// 走马灯末行：思考/工具行取最后一个非空行（与主流式的 live ticker 同口径），空则回落「思考中…」。
function lastLine(text: string): string {
  const lines = text.split("\n");
  for (let i = lines.length - 1; i >= 0; i--) {
    const s = lines[i].trim();
    if (s !== "") return s;
  }
  return "";
}

// /btw 侧问面板：当前 topic 的问答（流式 answer + 状态）、follow-up 输入框、历史列表、复制/取消。
// 状态类与 shell.module.css 的 .btw-status.is-* 一一对应；cancelled/interrupted 原本无对应样式，留空。
const btwStatusCls: Record<BtwStatus, string> = {
  running: shellStyles.isRunning,
  complete: shellStyles.isComplete,
  error: shellStyles.isError,
  cancelled: "",
  interrupted: "",
};
// 全页居中的模态弹窗（Dialog 原语：遮罩 + 焦点陷阱 + Esc/遮罩关闭，外观走 styles.css 的 btw 段；
// 由 .dialog-mask 居中）。Esc/× 只关闭面板（在跑的一轮继续跑，底栏图标再打开）；取消走面板内按钮。
export default function BtwPanel({ btw }: { btw: BtwController }) {
  const t = useT();
  const [draft, setDraft] = useState("");
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);
  const active = btw.active;
  const turns = active?.turns ?? [];
  const latest = turns.length > 0 ? turns[turns.length - 1] : null;
  const running = latest?.status === "running";

  const statusLabel = (s: BtwStatus): string => {
    switch (s) {
      case "running":
        return t("运行中");
      case "complete":
        return t("已完成");
      case "cancelled":
        return t("已取消");
      case "interrupted":
        return t("已中断");
      default:
        return t("已失败");
    }
  };

  const submit = useCallback(async () => {
    const q = draft.trim();
    if (q === "" || btw.busy) return;
    // active 为空（新 topic）时不带 recordId；带 recordId = 追加到该 topic 的 follow-up。
    const ok = await btw.ask(q, active?.id);
    if (ok) setDraft("");
  }, [draft, btw, active?.id]);

  const copyAnswer = useCallback(() => {
    if (!active) return;
    const answer = active.turns
      .slice()
      .reverse()
      .find((turn) => turn.answer.trim() !== "")?.answer;
    if (!answer) return;
    void copyText(answer).then((ok) => {
      if (!ok) {
        showToast(t("复制失败"), "error");
        return;
      }
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1800);
    });
  }, [active, t]);

  const historyNewestFirst = btw.records.slice().reverse();

  return (
    <Dialog open onRequestClose={btw.closePanel} label={t("旁路提问")} className={`${ui.dialog} ${shellStyles.btwPanel}`}>
      <div className={shellStyles.btwHeader}>
        <span className={shellStyles.btwTitle}>{t("旁路提问")}</span>
        <span className={shellStyles.btwSub}>{t("不进主对话")}</span>
        <button
          type="button"
          className={ui.iconBtn}
          onClick={btw.closePanel}
          aria-label={t("关闭旁路面板")}
          title={t("关闭旁路面板")}
        >
          <Icon name="close" size={14} strokeWidth={2} />
        </button>
      </div>

      <div className={shellStyles.btwBody}>
        {active ? (
          turns.map((turn, idx) => {
            const tr = btw.transientFor(active.id, idx);
            const ticker = tr.ticker !== "" ? tr.ticker : lastLine(tr.reasoning);
            return (
              <div className={shellStyles.btwTurn} key={`${active.id}:${idx}`}>
                <div className={shellStyles.btwQuestion}>{turn.question}</div>
                {turn.answer !== "" ? (
                  <div className={`${shellStyles.btwAnswer} ${streamStyles.mdBody}`}>
                    {/* 流式期用半截围栏补齐，终态按原文渲染（与主流式 LiveMarkdown 同口径）。 */}
                    <MemoMarkdown source={turn.status === "running" ? normalizePartialMarkdown(turn.answer) : turn.answer} />
                  </div>
                ) : null}
                {turn.status === "running" ? (
                  <div className={shellStyles.btwRunning} role="status" aria-label={t("生成中")}>
                    <span className={shellStyles.btwRunningTree} aria-hidden>
                      <PixelTree kind="sapling" growth scale={1.6} />
                    </span>
                    <span className={shellStyles.btwRunningText} title={ticker}>{ticker !== "" ? ticker : t("思考中…")}</span>
                  </div>
                ) : null}
                {turn.error ? <div className={shellStyles.btwError}>{turn.error}</div> : null}
                {turn.status !== "running" ? (
                  <div className={shellStyles.btwTurnMeta}>
                    <span className={btwStatusCls[turn.status] ? `${shellStyles.btwStatus} ${btwStatusCls[turn.status]}` : shellStyles.btwStatus}>{statusLabel(turn.status)}</span>
                  </div>
                ) : null}
              </div>
            );
          })
        ) : (
          <div className={shellStyles.btwEmpty}>{t("还没有旁路提问")}</div>
        )}
      </div>

      {active ? (
        <div className={shellStyles.btwActions}>
          <button
            type="button"
            className={ui.btnGhost}
            onClick={copyAnswer}
            disabled={!turns.some((turn) => turn.answer.trim() !== "")}
          >
            {copied ? t("已复制") : t("复制答案")}
          </button>
          {running ? (
            <button type="button" className={`${ui.btnDanger} ${shellStyles.btwCancelBtn}`} onClick={() => void btw.cancel(active.id)}>
              {t("取消旁路提问")}
            </button>
          ) : null}
        </div>
      ) : null}

      <div className={shellStyles.btwFollowup}>
        <textarea
          className={shellStyles.btwInput}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          placeholder={active ? t("继续追问…") : t("问一个旁路问题…")}
          rows={2}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              void submit();
            }
          }}
        />
        <button
          type="button"
          className={ui.btnPrimary}
          onClick={() => void submit()}
          disabled={draft.trim() === "" || btw.busy}
        >
          {btw.busy ? t("发送中…") : active ? t("追问") : t("提问")}
        </button>
      </div>

      <div className={shellStyles.btwHistory}>
        <div className={shellStyles.btwHistoryTitle}>{t("历史")}</div>
        {historyNewestFirst.length === 0 ? (
          <div className={shellStyles.btwEmpty}>{t("暂无历史")}</div>
        ) : (
          historyNewestFirst.map((rec) => {
            const last = rec.turns.length > 0 ? rec.turns[rec.turns.length - 1] : null;
            const q = rec.turns.length > 0 ? rec.turns[0].question : "";
            const st: BtwStatus = last ? last.status : "complete";
            return (
              <button
                type="button"
                key={rec.id}
                className={rec.id === active?.id ? `${shellStyles.btwHistoryItem} ${shellStyles.isActive}` : shellStyles.btwHistoryItem}
                onClick={() => btw.select(rec.id)}
                title={q}
              >
                <span className={shellStyles.btwHistoryQuestion}>{q}</span>
                {rec.id !== active?.id ? (
                  <span className={btwStatusCls[st] ? `${shellStyles.btwStatus} ${btwStatusCls[st]}` : shellStyles.btwStatus}>{statusLabel(st)}</span>
                ) : null}
              </button>
            );
          })
        )}
      </div>
    </Dialog>
  );
}
