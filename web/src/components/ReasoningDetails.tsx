// 已结束思考块唯一形态：默认收起的 details，展开看原文推理过程（.reasoning-block）。
// 段内正文分组 / 流式 live 尾块 / 工具回合分组三处共用，避免同一形态各写一份。
import { MemoMarkdown } from "./markdownParts";
import { useT } from "../i18n";

export function ReasoningDetails({ text }: { text: string }) {
  const t = useT();
  return (
    <details className="reasoning-block">
      <summary className="reasoning-head">{t("思考")}</summary>
      <div className="reasoning-body" tabIndex={0} role="region" aria-label={t("推理过程")}>
        <MemoMarkdown source={text} />
      </div>
    </details>
  );
}
