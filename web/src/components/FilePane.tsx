import { useEffect, useRef, useState } from "react";
import { getWorkspaceFile, toErrorMessage, workspaceFileRawUrl } from "../api/client";
import { useT } from "../i18n";
import { log } from "../log";
import type { WorkspaceFile } from "../types";
import { formatFileSize } from "../utils/fileSize";
import { ZoomableImage } from "./ImageLightbox";
import { HighlightedTokens, useHighlightedLines } from "./HighlightedCode";
import { languageOfPath } from "./codeLanguage";
import { MemoMarkdown } from "./markdownParts";
import { ui } from "./primitives";

// 只读文件查看 Tab：多 viewer（Markdown 渲染/源码切换、图片、过大/二进制提示），
// 打开到行时高亮并滚动到对应源码行；无任何编辑/保存能力。
export default function FilePane({
  threadId,
  path,
  line,
  endLine,
}: {
  threadId: string;
  path: string;
  line?: number;
  /** 行范围终点（含）；`path:start-end` 打开时与 line 一起高亮整段。 */
  endLine?: number;
}) {
  const t = useT();
  const [file, setFile] = useState<WorkspaceFile | null>(null);
  const [error, setError] = useState("");
  const [view, setView] = useState<"rendered" | "source">("source");
  const bodyRef = useRef<HTMLDivElement>(null);
  const isMarkdown = /\.(md|markdown)$/i.test(path);
  const rawUrl = workspaceFileRawUrl(threadId, path);

  useEffect(() => {
    const ctl = new AbortController();
    getWorkspaceFile(threadId, path, ctl.signal)
      .then((r) => {
        if (ctl.signal.aborted) return;
        setFile(r);
        setView(r.kind === "text" && isMarkdown && line === undefined ? "rendered" : "source");
      })
      .catch((e) => {
        if (ctl.signal.aborted) return;
        log.warn("workspace_files.read_failed", "工作区文件加载失败 path=" + path, e);
        setFile(null);
        setError(toErrorMessage(e));
      });
    return () => ctl.abort();
    // 同路径换目标行只改 line，不重拉文件内容。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [threadId, path]);

  // 行高亮后滚到可视区中央；文件未加载或不在源码视图时不动。
  useEffect(() => {
    if (line === undefined || view !== "source" || !file || file.kind !== "text") return;
    const el = bodyRef.current?.querySelector<HTMLElement>(`[data-line="${line}"]`);
    el?.scrollIntoView({ block: "center" });
  }, [line, endLine, view, file]);

  const download = (
    <a className="text-xs text-accent [text-decoration-line:none] hover:underline" href={rawUrl} download={path.split("/").pop() || "file"}>
      {t("下载文件")}
    </a>
  );
  const sizeText = file ? formatFileSize(file.size) : "";
  const showToggle = file?.kind === "text" && isMarkdown;
  // 源码视图按路径后缀着色（复用工具结果那套 Shiki 懒加载）；表外后缀或过大文件返回空，回落纯文本。
  const sourceText = file?.kind === "text" ? (file.text ?? "") : "";
  const colored = useHighlightedLines(sourceText, languageOfPath(path));

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 px-6 py-3 max-[720px]:p-2">
      <div className="flex flex-none flex-wrap items-center gap-2 border-b border-line pb-2 text-xs">
        <span className="truncate font-mono text-ink" title={path}>{path}</span>
        {sizeText ? <span className="text-2xs text-dim">{sizeText}</span> : null}
        <span className="flex-[1_1_auto]" />
        {showToggle ? (
          <div className="inline-flex overflow-hidden rounded-md border border-line" role="group" aria-label={t("源码")}>
            <button
              type="button"
              className={`cursor-pointer border-none px-2 py-[3px] font-[inherit] text-xs transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] ${view === "rendered" ? "bg-accent-soft font-semibold text-accent hover:bg-accent-soft" : "bg-transparent text-dim hover:bg-hover"}`}
              aria-pressed={view === "rendered"}
              onClick={() => setView("rendered")}
            >
              {t("渲染")}
            </button>
            <button
              type="button"
              className={`cursor-pointer border-none px-2 py-[3px] font-[inherit] text-xs transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] ${view === "source" ? "bg-accent-soft font-semibold text-accent hover:bg-accent-soft" : "bg-transparent text-dim hover:bg-hover"}`}
              aria-pressed={view === "source"}
              onClick={() => setView("source")}
            >
              {t("源码")}
            </button>
          </div>
        ) : null}
        {file ? download : null}
      </div>
      <div className="min-h-0 flex-1 overflow-auto rounded-md border border-line bg-panel [overscroll-behavior:contain]" ref={bodyRef}>
        {error !== "" ? <div className={`${ui.setError} flex flex-col items-start gap-2 p-4`} role="alert">{error}</div> : null}
        {!file && error === "" ? <div className={ui.setEmpty}>{t("加载中…")}</div> : null}
        {file?.kind === "too_large" ? (
          <div className="flex flex-col items-start gap-2 p-4 text-sm text-dim">
            <div>{t("文件过大，无法预览（{size}）", { size: sizeText })}</div>
            {download}
          </div>
        ) : null}
        {file?.kind === "binary" ? (
          <div className="flex flex-col items-start gap-2 p-4 text-sm text-dim">
            <div>{t("二进制文件，无法预览")}</div>
            {download}
          </div>
        ) : null}
        {file?.kind === "image" ? (
          <div className="flex items-start justify-center p-4">
            <ZoomableImage src={rawUrl} alt={path.split("/").pop() || path} className="h-auto max-w-full" />
          </div>
        ) : null}
        {file?.kind === "text" && view === "rendered" ? (
          <div className="px-4 py-3 text-sm">
            <MemoMarkdown source={file.text ?? ""} />
          </div>
        ) : null}
        {file?.kind === "text" && view === "source" ? (
          <div className="py-2 font-mono text-xs leading-[1.6]">
            {(file.text ?? "").split("\n").map((ln, i) => {
              const inRange = line !== undefined && i + 1 >= line && i + 1 <= (endLine ?? line);
              const tokens = colored?.[i];
              return (
                <div className={`flex items-start px-3 whitespace-pre-wrap [overflow-wrap:anywhere] ${inRange ? "bg-accent-soft shadow-[inset_2px_0_0_var(--tree-accent)]" : ""}`} data-line={i + 1} key={i + 1}>
                  <span className="flex-[0_0_48px] pr-3 text-right text-faint tabular-nums select-none">{i + 1}</span>
                  <span className="min-w-0 flex-[1_1_auto] text-ink">
                    {tokens === undefined || tokens.length === 0 ? ln || " " : <HighlightedTokens tokens={tokens} />}
                  </span>
                </div>
              );
            })}
          </div>
        ) : null}
      </div>
    </div>
  );
}
