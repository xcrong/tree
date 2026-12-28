import { useState } from "react";
import type { GitFileDiff } from "../../types";
import { useT } from "../../i18n";
import { useOpenFile } from "../openFile";
import styles from "./git.module.css";
import { Hint } from "./shared";

// 差异行渲染（「更改」与「历史」两页共用）：行号双列 + 文本，hunk 头右侧可挂操作钮。
// 加/删行文字沿用 .git-add/.git-del 语义色，底色由行类给。

interface HunkAction {
  label: string;
  onAct: (index: number) => void;
  disabled?: boolean;
}

function ImageSide({ label, url }: { label: string; url: string }) {
  const t = useT();
  const [failed, setFailed] = useState(false);
  return (
    <div className={styles.gvImagePanel}>
      <div className={styles.gvImageLabel}>{label}</div>
      <div className={styles.gvImageCanvas}>
        {failed ? (
          <span className={styles.gvImageError}>{t("图片加载失败")}</span>
        ) : (
          <img
            className={styles.gvImagePreview}
            src={url}
            alt={label}
            loading="lazy"
            onError={() => setFailed(true)}
          />
        )}
      </div>
    </div>
  );
}

export function DiffBody({
  filePath,
  file,
  error,
  wrap,
  imageUrls,
  hunkAction,
  hunkTitle,
}: {
  filePath?: string;
  file?: GitFileDiff;
  error?: string;
  wrap: boolean;
  imageUrls?: { old?: string; new?: string };
  hunkAction?: HunkAction;
  hunkTitle?: string;
}) {
  const t = useT();
  const openCtx = useOpenFile();
  if (error) return <Hint text={error} />;
  if (!file) return <Hint text={t("加载中…")} />;
  if (file.tooLarge) return <Hint text={t("差异内容过大，未加载以保持界面可用")} />;
  const oldUrl = file.image?.old ? imageUrls?.old : undefined;
  const newUrl = file.image?.new ? imageUrls?.new : undefined;
  if (oldUrl || newUrl) {
    const oldLabel = oldUrl && newUrl ? t("旧") : t("已删除图片");
    const newLabel = oldUrl && newUrl ? t("新") : t("新增图片");
    return (
      <div className={styles.gvImageDiff}>
        {oldUrl ? <ImageSide key={oldUrl} label={oldLabel} url={oldUrl} /> : null}
        {newUrl ? <ImageSide key={newUrl} label={newLabel} url={newUrl} /> : null}
      </div>
    );
  }
  if (file.binary) return <Hint text={t("二进制文件")} />;
  if (file.lines.length === 0) return <Hint text={t("无文本更改")} />;
  return (
    <div className={wrap ? `${styles.gvDiff} ${styles.isWrap}` : styles.gvDiff}>
      {file.lines.map((ln, i) => {
        if (ln.kind === "hunk") {
          const index = ln.hunkIndex;
          return (
            <div className={`${styles.gvDiffRow} ${styles.isHunk}`} key={i} title={hunkTitle}>
              <span className={styles.gvDiffGutter} />
              <span className={styles.gvDiffGutter} />
              <span className={`${styles.gvDiffText} ${styles.gvDiffHunkText}`}>{ln.text || " "}</span>
              {hunkAction && index !== undefined ? (
                <button
                  type="button"
                  className={`${styles.gvBtn} ${styles.gvHunkBtn}`}
                  disabled={hunkAction.disabled}
                  onClick={() => hunkAction.onAct(index)}
                >
                  {hunkAction.label}
                </button>
              ) : null}
            </div>
          );
        }
        const tone = ln.kind === "add" ? ` ${styles.isAdd}` : ln.kind === "del" ? ` ${styles.isDel}` : "";
        const textTone = ln.kind === "add" ? ` ${styles.gitAdd}` : ln.kind === "del" ? ` ${styles.gitDel}` : "";
        return (
          <div className={`${styles.gvDiffRow}${tone}`} key={i}>
            <span className={styles.gvDiffGutter}>{ln.oldLn ?? ""}</span>
            {openCtx && filePath && ln.newLn !== undefined && ln.kind !== "del" ? (
              <button
                type="button"
                className={`${styles.gvDiffGutter} ${styles.gvDiffLnLink}`}
                title={t("打开文件 {path} · 第 {line} 行", { path: filePath, line: ln.newLn })}
                onClick={() => openCtx.openFile(filePath, ln.newLn)}
              >
                {ln.newLn}
              </button>
            ) : (
              <span className={styles.gvDiffGutter}>{ln.newLn ?? ""}</span>
            )}
            <span className={`${styles.gvDiffText}${textTone}`}>{ln.text || " "}</span>
          </div>
        );
      })}
    </div>
  );
}
