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
import { TreeGrove } from "./TreeCursor";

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
    <Dialog open onRequestClose={btw.closePanel} label={t("旁路提问")} className="btw-panel">
      <div className="btw-header">
        <span className="btw-title">{t("旁路提问")}</span>
        <span className="btw-sub">{t("不进主对话")}</span>
        <button
          type="button"
          className="btw-icon-btn"
          onClick={btw.closePanel}
          aria-label={t("关闭旁路面板")}
          title={t("关闭旁路面板")}
        >
          <Icon name="close" size={14} strokeWidth={2} />
        </button>
      </div>

      <div className="btw-body">
        {active ? (
          turns.map((turn, idx) => {
            const tr = btw.transientFor(active.id, idx);
            const ticker = tr.ticker !== "" ? tr.ticker : lastLine(tr.reasoning);
            return (
              <div className="btw-turn" key={`${active.id}:${idx}`}>
                <div className="btw-question">{turn.question}</div>
                {turn.answer !== "" ? (
                  <div className="btw-answer md-body">
                    {/* 流式期用半截围栏补齐，终态按原文渲染（与主流式 LiveMarkdown 同口径）。 */}
                    <MemoMarkdown source={turn.status === "running" ? normalizePartialMarkdown(turn.answer) : turn.answer} />
                  </div>
                ) : null}
                {turn.status === "running" ? (
                  <div className="btw-running" role="status" aria-label={t("生成中")}>
                    <TreeGrove />
                    <span className="btw-running-text" title={ticker}>{ticker !== "" ? ticker : t("思考中…")}</span>
                  </div>
                ) : null}
                {turn.error ? <div className="btw-error">{turn.error}</div> : null}
                <div className="btw-turn-meta">
                  <span className={`btw-status is-${turn.status}`}>{statusLabel(turn.status)}</span>
                </div>
              </div>
            );
          })
        ) : (
          <div className="btw-empty">{t("还没有旁路提问")}</div>
        )}
      </div>

      {active ? (
        <div className="btw-actions">
          <button
            type="button"
            className="btw-btn"
            onClick={copyAnswer}
            disabled={!turns.some((turn) => turn.answer.trim() !== "")}
          >
            {copied ? t("已复制") : t("复制答案")}
          </button>
          {running ? (
            <button type="button" className="btw-btn is-danger" onClick={() => void btw.cancel(active.id)}>
              {t("取消旁路提问")}
            </button>
          ) : null}
        </div>
      ) : null}

      <div className="btw-followup">
        <textarea
          className="btw-input"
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
          className="btw-btn is-primary"
          onClick={() => void submit()}
          disabled={draft.trim() === "" || btw.busy}
        >
          {btw.busy ? t("发送中…") : active ? t("追问") : t("提问")}
        </button>
      </div>

      <div className="btw-history">
        <div className="btw-history-title">{t("历史")}</div>
        {historyNewestFirst.length === 0 ? (
          <div className="btw-empty">{t("暂无历史")}</div>
        ) : (
          historyNewestFirst.map((rec) => {
            const last = rec.turns.length > 0 ? rec.turns[rec.turns.length - 1] : null;
            const q = rec.turns.length > 0 ? rec.turns[0].question : "";
            const st: BtwStatus = last ? last.status : "complete";
            return (
              <button
                type="button"
                key={rec.id}
                className={rec.id === active?.id ? "btw-history-item is-active" : "btw-history-item"}
                onClick={() => btw.select(rec.id)}
                title={q}
              >
                <span className="btw-history-question">{q}</span>
                <span className={`btw-status is-${st}`}>{statusLabel(st)}</span>
              </button>
            );
          })
        )}
      </div>
    </Dialog>
  );
}
