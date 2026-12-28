import { useEffect, useState } from "react";
import { listWorkspaceDir, toErrorMessage } from "../api/client";
import { useT } from "../i18n";
import { log } from "../log";
import type { WorkspaceDir, WorkspaceEntry } from "../types";
import { formatFileSize } from "../utils/fileSize";
import { Icon } from "./icons";

// 工作区只读目录浏览（相对 Thread 工作区根）：面包屑 + 上级 + 显示隐藏项 +
// 目录在前文件在后 + 超限「更多」；点目录进入，点文件交给 onOpenFile 打开 File Tab。
export default function WorkspaceFiles({
  threadId,
  initialPath = "",
  onOpenFile,
}: {
  threadId: string;
  /** 初始目录（相对工作区根；目录 chip 打开时指向那个目录，空=根）。 */
  initialPath?: string;
  onOpenFile: (path: string, line?: number) => void;
}) {
  const t = useT();
  const [dirPath, setDirPath] = useState(initialPath);
  const [hidden, setHidden] = useState(false);
  const [limit, setLimit] = useState(500);
  const [dir, setDir] = useState<WorkspaceDir | null>(null);
  const [error, setError] = useState("");

  // 切 Thread（key 重挂）或换目录/隐藏项/上限时重拉；abort 丢掉过期响应。
  useEffect(() => {
    const ctl = new AbortController();
    listWorkspaceDir(threadId, dirPath, hidden, limit, ctl.signal)
      .then((r) => {
        if (ctl.signal.aborted) return;
        setDir(r);
        setError("");
      })
      .catch((e) => {
        if (ctl.signal.aborted) return;
        log.warn("workspace_files.list_failed", "工作区目录加载失败", e);
        setDir(null);
        setError(toErrorMessage(e));
      });
    return () => ctl.abort();
  }, [threadId, dirPath, hidden, limit]);

  const goTo = (path: string) => {
    setError("");
    setDir(null);
    setDirPath(path);
    setLimit(500);
  };

  const crumbs: { label: string; path: string }[] = [{ label: t("工作区根目录"), path: "" }];
  if (dirPath) {
    const segs = dirPath.split("/");
    let cur = "";
    for (const seg of segs) {
      cur = cur ? `${cur}/${seg}` : seg;
      crumbs.push({ label: seg, path: cur });
    }
  }
  const shown = dir?.path === dirPath ? dir : null;
  const parent = shown?.parent ?? (dirPath.includes("/") ? dirPath.slice(0, dirPath.lastIndexOf("/")) : "");
  const loading = shown === null && error === "";

  const row = (e: WorkspaceEntry) => (
    <button
      type="button"
      className={e.hidden ? "wf-row is-hidden" : "wf-row"}
      key={e.path}
      title={e.path}
      onClick={() => (e.isDir ? goTo(e.path) : onOpenFile(e.path))}
    >
      <Icon name={e.isDir ? "folder" : "file"} size={13} />
      <span className="wf-row-name">{e.name}</span>
      {!e.isDir && e.size !== undefined ? <span className="wf-row-size">{formatFileSize(e.size)}</span> : null}
      {e.isDir ? <span className="wf-row-arrow" aria-hidden="true">›</span> : null}
    </button>
  );

  return (
    <div className="wf-pane">
      <div className="wf-head">
        <nav className="wf-crumbs" aria-label={t("工作区文件")}>
          {crumbs.map((c, i) => (
            <span className="wf-crumb" key={c.path || "root"}>
              {i > 0 ? <span className="wf-crumb-sep" aria-hidden="true">/</span> : null}
              <button
                type="button"
                className="wf-crumb-btn"
                onClick={() => goTo(c.path)}
                disabled={c.path === dirPath}
              >
                {c.label}
              </button>
            </span>
          ))}
        </nav>
        <button
          type="button"
          className="wf-up-btn"
          onClick={() => goTo(parent)}
          disabled={parent === ""}
          title={t("上一级")}
          aria-label={t("上一级")}
        >
          <Icon name="arrow-up" size={14} />
        </button>
        <label className="wf-toggle">
          <input
            type="checkbox"
            checked={hidden}
            onChange={(ev) => {
              setHidden(ev.target.checked);
              setLimit(500);
              setError("");
              setDir(null);
            }}
          />
          <span>{t("显示隐藏项")}</span>
        </label>
      </div>
      {error !== "" ? <div className="set-error wf-error" role="alert">{error}</div> : null}
      <div className="wf-list" role="list">
        {loading ? <div className="set-empty">{t("加载中…")}</div> : null}
        {shown?.entries.map(row)}
        {shown && shown.entries.length === 0 && error === "" ? <div className="set-empty">{t("此目录为空")}</div> : null}
        {shown?.truncated ? (
          <button
            type="button"
            className="wf-more"
            onClick={() => setLimit((n) => Math.min(2000, n + 500))}
          >
            {t("更多")}
          </button>
        ) : null}
      </div>
    </div>
  );
}
