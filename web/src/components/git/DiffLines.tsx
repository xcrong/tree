import type { GitFileDiff } from "../../types";
import { Hint } from "./shared";

// 差异行渲染（「更改」与「历史」两页共用）：行号双列 + 文本，hunk 头右侧可挂操作钮。
// 加/删行文字沿用 .git-add/.git-del 语义色，底色由 gitview.css 的行类给。

export interface HunkAction {
  label: string;
  onAct: (index: number) => void;
  disabled?: boolean;
}

export function DiffBody({
  file,
  error,
  wrap,
  hunkAction,
  hunkTitle,
}: {
  file?: GitFileDiff;
  error?: string;
  wrap: boolean;
  hunkAction?: HunkAction;
  hunkTitle?: string;
}) {
  if (error) return <Hint text={error} />;
  if (!file) return <Hint text="加载中…" />;
  if (file.binary) return <Hint text="二进制文件" />;
  if (file.tooLarge) return <Hint text="差异内容过大，未加载以保持界面可用" />;
  if (file.lines.length === 0) return <Hint text="无文本更改" />;
  return (
    <div className={wrap ? "gv-diff is-wrap" : "gv-diff"}>
      {file.lines.map((ln, i) => {
        if (ln.kind === "hunk") {
          const index = ln.hunkIndex;
          return (
            <div className="gv-diff-row is-hunk" key={i} title={hunkTitle}>
              <span className="gv-diff-gutter" />
              <span className="gv-diff-gutter" />
              <span className="gv-diff-text gv-diff-hunk-text">{ln.text || " "}</span>
              {hunkAction && index !== undefined ? (
                <button
                  type="button"
                  className="gv-btn gv-hunk-btn"
                  disabled={hunkAction.disabled}
                  onClick={() => hunkAction.onAct(index)}
                >
                  {hunkAction.label}
                </button>
              ) : null}
            </div>
          );
        }
        const tone = ln.kind === "add" ? " is-add" : ln.kind === "del" ? " is-del" : "";
        const textTone = ln.kind === "add" ? " git-add" : ln.kind === "del" ? " git-del" : "";
        return (
          <div className={`gv-diff-row${tone}`} key={i}>
            <span className="gv-diff-gutter">{ln.oldLn ?? ""}</span>
            <span className="gv-diff-gutter">{ln.newLn ?? ""}</span>
            <span className={`gv-diff-text${textTone}`}>{ln.text || " "}</span>
          </div>
        );
      })}
    </div>
  );
}
