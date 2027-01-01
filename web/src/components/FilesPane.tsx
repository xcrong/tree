import { useCallback, useEffect, useState, type PointerEvent as ReactPointerEvent } from "react";
import { useT } from "../i18n";
import { FILES_PANE_WIDTH_KEY, readString, writeString } from "../utils/appStorage";
import FilePane from "./FilePane";
import { useIsCompact } from "./git/shared";
import { Icon } from "./icons";
import WorkspaceFiles from "./WorkspaceFiles";

// VS Code 式文件分栏：左侧工作区树 + 可拖拽分隔条 + 右侧只读预览，整块占满「文件」Tab 主区。
// 树宽是本机视图偏好（落 appStorage）；预览文件与目标行只存 App 内存态，不落盘。
const TREE_DEFAULT_WIDTH = 280;
const TREE_MIN_WIDTH = 200;
const TREE_MAX_WIDTH = 560;
const RESIZE_STEP = 20;

function clampTreeWidth(w: number): number {
  if (!Number.isFinite(w)) return TREE_DEFAULT_WIDTH;
  return Math.max(TREE_MIN_WIDTH, Math.min(TREE_MAX_WIDTH, Math.round(w)));
}

// 拖拽按位移直接改宽：move/up/cancel 都挂 window，指针拖出栏外也不丢事件；
// pointercancel 也要摘（触屏被系统手势接管时只发 cancel，不摘会留下拖拽监听跟着指针跑）。
function startTreeResize(
  e: ReactPointerEvent<HTMLDivElement>,
  width: number,
  onWidth: (w: number) => void,
): void {
  e.preventDefault();
  const startX = e.clientX;
  const startWidth = width;
  const onMove = (ev: PointerEvent) => onWidth(clampTreeWidth(startWidth + ev.clientX - startX));
  const stop = () => {
    window.removeEventListener("pointermove", onMove);
    window.removeEventListener("pointerup", stop);
    window.removeEventListener("pointercancel", stop);
  };
  window.addEventListener("pointermove", onMove);
  window.addEventListener("pointerup", stop);
  window.addEventListener("pointercancel", stop);
}

export default function FilesPane({
  threadId,
  selectedPath = "",
  line,
  endLine,
  initialDir = "",
  dirSeq = 0,
  onOpenFile,
}: {
  threadId: string;
  /** 当前预览的文件路径；与 line/endLine 一起由 App 内存态按 Thread 维护。 */
  selectedPath?: string;
  line?: number;
  /** 行范围终点（含）；`path:start-end` 形式打开时高亮整段。 */
  endLine?: number;
  /** 目录 chip 的落点；dirSeq 变化重挂左树重新定位。 */
  initialDir?: string;
  dirSeq?: number;
  onOpenFile: (path: string, line?: number, endLine?: number) => void;
}) {
  const t = useT();
  const compact = useIsCompact();
  const [paneWidth, setPaneWidth] = useState(() => {
    const raw = Number(readString(FILES_PANE_WIDTH_KEY));
    return clampTreeWidth(raw > 0 ? raw : TREE_DEFAULT_WIDTH);
  });
  const setWidth = useCallback((w: number) => setPaneWidth(clampTreeWidth(w)), []);
  useEffect(() => {
    writeString(FILES_PANE_WIDTH_KEY, String(paneWidth));
  }, [paneWidth]);

  return (
    <div className="flex min-h-0 min-w-0 flex-1 bg-base">
      <aside
        className="min-h-0 min-w-0 flex-none border-r border-line bg-panel max-[720px]:min-w-[110px]"
        style={compact ? { width: "38%" } : { width: paneWidth }}
      >
        <WorkspaceFiles
          key={`${threadId}\n${dirSeq}`}
          threadId={threadId}
          initialDir={initialDir}
          selectedPath={selectedPath}
          onOpenFile={onOpenFile}
        />
      </aside>
      {compact ? null : (
        <div
          className="relative z-[5] mx-[-4px] flex-[0_0_8px] cursor-ew-resize [touch-action:none] after:absolute after:top-0 after:bottom-0 after:left-[3px] after:w-px after:bg-transparent after:content-[''] hover:after:bg-accent focus-visible:after:bg-accent max-[720px]:hidden"
          role="separator"
          aria-orientation="vertical"
          aria-label={t("调整文件树宽度")}
          aria-valuemin={TREE_MIN_WIDTH}
          aria-valuemax={TREE_MAX_WIDTH}
          aria-valuenow={paneWidth}
          tabIndex={0}
          onPointerDown={(e) => startTreeResize(e, paneWidth, setWidth)}
          onKeyDown={(e) => {
            if (e.key === "ArrowLeft") setWidth(paneWidth - RESIZE_STEP);
            else if (e.key === "ArrowRight") setWidth(paneWidth + RESIZE_STEP);
            else if (e.key === "Home") setWidth(TREE_MIN_WIDTH);
            else if (e.key === "End") setWidth(TREE_MAX_WIDTH);
            else return;
            e.preventDefault();
          }}
        />
      )}
      <section className="flex min-h-0 min-w-0 flex-1 flex-col">
        {selectedPath ? (
          <FilePane key={`${threadId}\n${selectedPath}`} threadId={threadId} path={selectedPath} line={line} endLine={endLine} />
        ) : (
          <div className="flex flex-1 flex-col items-center justify-center gap-2 text-sm text-dim">
            <Icon name="file" size={28} />
            <span>{t("从左侧选择文件查看")}</span>
          </div>
        )}
      </section>
    </div>
  );
}
