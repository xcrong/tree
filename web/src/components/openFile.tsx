import { createContext, useContext, useEffect } from "react";
import { useT } from "../i18n";
import type { WorkspacePathKind } from "../types";
import type { WorkspacePathLink } from "../utils/pathLink";

// 打开工作区文件的上下文：App 在主视图子树提供；无 Provider（单测/独立组件）时
// 路径 chip 全部退化为普通文本，不留死链。
export interface OpenFileContextValue {
  openFile(path: string, line?: number, endLine?: number): void;
  /** 已确认的路径类型（file|dir|missing|denied）；尚未确认/无法判定时为 undefined。 */
  pathKind(path: string): WorkspacePathKind | undefined;
  /** 声明渲染用到了该路径：未确认的由 App 汇聚成批探测，确认 missing/denied 后 chip 退化为普通 code。 */
  ensurePathKind(path: string): void;
}

export const OpenFileContext = createContext<OpenFileContextValue | null>(null);

export function useOpenFile(): OpenFileContextValue | null {
  return useContext(OpenFileContext);
}

/** 工作区/允许的绝对路径 chip：消息/diff 中一致的可点入口，打开到可选行号；
 * 已确认不存在（missing）或不在允许根内（denied，系统路径）的路径退化为普通行内 code
 *（不高亮不可点），不再点了才 toast 报错。 */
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
  const ensure = open.ensurePathKind;
  useEffect(() => {
    ensure(link.path);
  }, [ensure, link.path]);
  const kind = open.pathKind(link.path);
  if (kind === "missing" || kind === "denied") return <code>{label}</code>;
  return (
    <button
      type="button"
      className="mx-px inline-block cursor-pointer rounded-sm border border-accent-line bg-accent-soft px-[5px] align-baseline font-mono text-[0.92em] leading-[1.25] text-accent hover:bg-accent-press"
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
