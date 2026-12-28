import { useEffect, useRef, useState } from "react";
import { useT } from "../i18n";
import { copyText } from "../utils/clipboard";
import { insertIntoThread } from "./tailInsert";
import shellStyles from "./shell.module.css";

// 瞬态反馈（已复制 / 复制失败 / 已填入）的存续时长：与代码块复制钮同口径 1.8s。
const FEEDBACK_MS = 1800;

type Feedback = "" | "copied" | "copy-failed" | "inserted";

// 消息级操作条：复制全文 / 把全文追加进尾输入 /（用户消息）从此处分叉。
// 组件不写死挂点容器：调用方把本组件放进带 position:relative 的消息容器即可，
// 显隐由容器 hover / focus-within 规则（见 styles.css .msg-actions）控制。
export default function MsgActions({
  threadId,
  text,
  label,
  onFork,
}: {
  threadId: string;
  text: string;
  label?: string;
  /** 仅用户消息传：显示「从此处分叉」，由调用方按该用户消息下标落后端 fork。 */
  onFork?: () => void;
}) {
  const t = useT();
  const [feedback, setFeedback] = useState<Feedback>("");
  const timerRef = useRef<number | null>(null);
  // 复制走异步 Promise：await 期间组件可能已卸载（切 Thread / 全量刷新换 key），
  // 落地时先看这个标记，卸载后既不写状态也不留裸定时器。
  const aliveRef = useRef(true);

  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, []);

  const flash = (f: Feedback) => {
    if (!aliveRef.current) return;
    setFeedback(f);
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      if (aliveRef.current) setFeedback("");
    }, FEEDBACK_MS);
  };

  // 纯空白没有可复制/可填入的内容：仅在没有分叉入口时整条不渲染，
  // 免得留点了没反应的死键；纯图片用户消息仍能分叉。
  const hasText = text.trim() !== "";
  if (!hasText && !onFork) return null;

  const scope = label ?? t("这条消息");
  const copied = feedback === "copied";
  const failed = feedback === "copy-failed";
  const inserted = feedback === "inserted";

  return (
    <div className={shellStyles.msgActions} role="group" aria-label={t("{scope}的操作", { scope })}>
      {hasText && (
        <button
          type="button"
          className={`${shellStyles.msgActionBtn}${copied ? ` ${shellStyles.isOk}` : failed ? ` ${shellStyles.isDanger}` : ""}`}
          aria-label={copied ? t("已复制") : failed ? t("复制失败") : t("复制{scope}", { scope })}
          title={copied ? t("已复制") : failed ? t("复制失败，请再试一次") : t("复制{scope}全文", { scope })}
          onClick={() => {
            void copyText(text).then((ok) => flash(ok ? "copied" : "copy-failed"));
          }}
        >
          {copied ? t("已复制") : failed ? t("复制失败") : t("复制")}
        </button>
      )}
      {hasText && (
        <button
          type="button"
          className={`${shellStyles.msgActionBtn}${inserted ? ` ${shellStyles.isOk}` : ""}`}
          aria-label={inserted ? t("已填入输入框") : t("把{scope}填入输入框", { scope })}
          title={t("追加进输入框")}
          onClick={() => {
            insertIntoThread(threadId, text);
            flash("inserted");
          }}
        >
          {inserted ? t("已填入") : t("填入输入框")}
        </button>
      )}
      {onFork && (
        <button
          type="button"
          className={shellStyles.msgActionBtn}
          aria-label={t("从此处分叉")}
          title={t("以这条用户消息为结尾创建新 Thread")}
          onClick={onFork}
        >
          {t("从此处分叉")}
        </button>
      )}
    </div>
  );
}
