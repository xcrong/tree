import { createContext, useContext } from "react";
import { useT } from "../i18n";
import type { WorkspacePathLink } from "../utils/pathLink";

// 打开工作区文件的上下文：App 在主视图子树提供；无 Provider（单测/独立组件）时
// 路径 chip 全部退化为普通文本，不留死链。
export interface OpenFileContextValue {
  openFile(path: string, line?: number, endLine?: number): void;
}

export const OpenFileContext = createContext<OpenFileContextValue | null>(null);

export function useOpenFile(): OpenFileContextValue | null {
  return useContext(OpenFileContext);
}

/** 工作区路径 chip：消息/diff 中一致的可点入口，打开到可选行号。 */
export function PathChip({
  link,
  label,
  open,
}: {
  link: WorkspacePathLink;
  label: string;
  open: OpenFileContextValue;
}) {
  const t = useT();
  return (
    <button
      type="button"
      className="wf-path-chip"
      title={link.line !== undefined
        ? link.endLine !== undefined
          ? t("打开文件 {path} · 第 {line}–{endLine} 行", { path: link.path, line: link.line, endLine: link.endLine })
          : t("打开文件 {path} · 第 {line} 行", { path: link.path, line: link.line })
        : t("打开文件 {path}", { path: link.path })}
      onClick={() => open.openFile(link.path, link.line, link.endLine)}
    >
      {label}
    </button>
  );
}
