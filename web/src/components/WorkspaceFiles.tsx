import { useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { listWorkspaceDir, toErrorMessage } from "../api/client";
import { useT } from "../i18n";
import { log } from "../log";
import type { WorkspaceDir, WorkspaceEntry } from "../types";
import { formatFileSize } from "../utils/fileSize";
import { Icon } from "./icons";

type DirState =
  | { status: "loading" }
  | { status: "ready"; entries: WorkspaceEntry[]; truncated: boolean }
  | { status: "error"; error: string };

interface FetchSpec {
  threadId: string;
  hidden: boolean;
  limit: number;
  retry: number;
}

const FIRST_LIMIT = 500;
const MAX_LIMIT = 2000;
const BASE_INDENT = 8;
const INDENT_STEP = 16;

// 目录路径的逐级前缀（不含根 ""）："a/b/c" → ["a", "a/b", "a/b/c"]。
function ancestorPaths(path: string): string[] {
  if (!path) return [];
  const out: string[] = [];
  let cur = "";
  for (const seg of path.split("/")) {
    cur = cur ? `${cur}/${seg}` : seg;
    out.push(cur);
  }
  return out;
}

// 根恒可见；只有祖先全部展开的目录才发请求并渲染其子行。
function visibleDirs(expanded: readonly string[]): string[] {
  const set = new Set(expanded);
  return ["", ...[...set].filter((p) => p !== "" && ancestorPaths(p).every((a) => set.has(a)))];
}

function sameSpec(a: FetchSpec | undefined, b: FetchSpec): boolean {
  return (
    a !== undefined &&
    a.threadId === b.threadId &&
    a.hidden === b.hidden &&
    a.limit === b.limit &&
    a.retry === b.retry
  );
}

// 收起目录时释放该目录及所有子孙的 listing / limit / retry（pi-roam Files pane 口径）。
function pruneBelow<T>(map: Record<string, T>, path: string): Record<string, T> {
  const next: Record<string, T> = {};
  for (const [k, v] of Object.entries(map)) {
    if (k === path || k.startsWith(`${path}/`)) continue;
    next[k] = v;
  }
  return next;
}

// 工作区只读目录树（相对 Thread 工作区根）：每个可见目录各自一份 listing，
// 展开懒加载、收起释放子树、超限「更多」单目录递增、失败行可重试；点文件交给 onOpenFile。
export default function WorkspaceFiles({
  threadId,
  initialPath = "",
  onOpenFile,
}: {
  threadId: string;
  /** 目录 chip 打开时指向的目录（相对工作区根）；自动展开其各级祖先并滚动高亮该行。 */
  initialPath?: string;
  onOpenFile: (path: string, line?: number) => void;
}) {
  const t = useT();
  // 落点是隐藏目录时默认打开隐藏项，免得目标行根本不在列表里。
  const [hidden, setHidden] = useState(() => initialPath.split("/").some((s) => s.startsWith(".")));
  const [expanded, setExpanded] = useState<string[]>(() => ancestorPaths(initialPath));
  const [dirs, setDirs] = useState<Record<string, DirState>>({});
  const [limits, setLimits] = useState<Record<string, number>>({});
  const [retries, setRetries] = useState<Record<string, number>>({});
  const listRef = useRef<HTMLDivElement>(null);
  const issuedRef = useRef(new Map<string, FetchSpec>());
  const controllersRef = useRef(new Map<string, AbortController>());
  const scrolledRef = useRef(false);

  const visible = useMemo(() => visibleDirs(expanded), [expanded]);

  // 按「可见目录 × 请求参数」核对在途请求：只拉新增目录或参数变化（更多/重试/隐藏项）的目录，
  // 其余保留已加载 listing；收起或卸载时 abort 过期请求，避免旧响应回填。
  useEffect(() => {
    const wanted = new Map<string, FetchSpec>();
    for (const p of visible) {
      wanted.set(p, { threadId, hidden, limit: limits[p] ?? FIRST_LIMIT, retry: retries[p] ?? 0 });
    }
    for (const [p, ctl] of controllersRef.current) {
      const spec = wanted.get(p);
      if (spec === undefined || !sameSpec(issuedRef.current.get(p), spec)) {
        ctl.abort();
        controllersRef.current.delete(p);
        issuedRef.current.delete(p);
      }
    }
    for (const [p, spec] of wanted) {
      if (sameSpec(issuedRef.current.get(p), spec)) continue;
      issuedRef.current.set(p, spec);
      const ctl = new AbortController();
      controllersRef.current.set(p, ctl);
      void listWorkspaceDir(threadId, p, spec.hidden, spec.limit, ctl.signal)
        .then((r: WorkspaceDir) => {
          if (ctl.signal.aborted) return;
          setDirs((prev) => ({ ...prev, [p]: { status: "ready", entries: r.entries, truncated: r.truncated } }));
        })
        .catch((e: unknown) => {
          if (ctl.signal.aborted) return;
          log.warn("workspace_files.list_failed", "工作区目录加载失败", e);
          setDirs((prev) => ({ ...prev, [p]: { status: "error", error: toErrorMessage(e) } }));
        });
    }
  }, [threadId, hidden, visible, limits, retries]);

  useEffect(() => {
    const controllers = controllersRef.current;
    const issued = issuedRef.current;
    return () => {
      for (const ctl of controllers.values()) ctl.abort();
      controllers.clear();
      issued.clear();
    };
  }, []);

  // initialPath 目录的 listing 就绪后，把那一行滚到可视区（只滚一次）。
  useEffect(() => {
    if (initialPath === "" || scrolledRef.current) return;
    const state = dirs[initialPath];
    if (state === undefined || state.status !== "ready") return;
    const nodes = listRef.current?.querySelectorAll<HTMLElement>("[data-path]");
    const row = nodes ? [...nodes].find((n) => n.dataset.path === initialPath) : undefined;
    if (!row) return;
    row.scrollIntoView({ block: "nearest" });
    scrolledRef.current = true;
  }, [dirs, initialPath]);

  const toggleDir = (path: string) => {
    if (expanded.includes(path)) {
      setExpanded((prev) => prev.filter((p) => p !== path));
      setDirs((prev) => pruneBelow(prev, path));
      setLimits((prev) => pruneBelow(prev, path));
      setRetries((prev) => pruneBelow(prev, path));
    } else {
      setExpanded((prev) => (prev.includes(path) ? prev : [...prev, path]));
      setDirs((prev) => ({ ...prev, [path]: { status: "loading" } }));
    }
  };

  const moreDir = (path: string) => {
    setLimits((prev) => ({ ...prev, [path]: Math.min(MAX_LIMIT, (prev[path] ?? FIRST_LIMIT) + 500) }));
    setDirs((prev) => ({ ...prev, [path]: { status: "loading" } }));
  };

  const retryDir = (path: string) => {
    setRetries((prev) => ({ ...prev, [path]: (prev[path] ?? 0) + 1 }));
    setDirs((prev) => ({ ...prev, [path]: { status: "loading" } }));
  };

  const indent = (depth: number): CSSProperties => ({ paddingLeft: `${BASE_INDENT + depth * INDENT_STEP}px` });

  const renderChildren = (parentPath: string, depth: number): ReactNode => {
    const state: DirState = dirs[parentPath] ?? { status: "loading" };
    if (state.status === "loading") {
      return (
        <div className="wf-tree-note" style={indent(depth)}>
          {t("加载中…")}
        </div>
      );
    }
    if (state.status === "error") {
      return (
        <button
          type="button"
          className="wf-row wf-error wf-tree-error"
          style={indent(depth)}
          title={t("重试")}
          onClick={() => retryDir(parentPath)}
        >
          <Icon name="refresh" size={13} />
          <span className="wf-row-name">{state.error}</span>
          <span className="wf-tree-retry">{t("重试")}</span>
        </button>
      );
    }
    if (state.entries.length === 0) {
      return (
        <div className="wf-tree-note" style={indent(depth)}>
          {t("此目录为空")}
        </div>
      );
    }
    return (
      <>
        {state.entries.map((e) => {
          const rowClass = `wf-row${e.hidden ? " is-hidden" : ""}${e.path === initialPath ? " is-target" : ""}`;
          if (e.isDir) {
            const isOpen = expanded.includes(e.path);
            return (
              <div key={e.path}>
                <button
                  type="button"
                  className={`${rowClass} wf-tree-dir`}
                  style={indent(depth)}
                  data-path={e.path}
                  title={e.path}
                  aria-expanded={isOpen}
                  onClick={() => toggleDir(e.path)}
                >
                  <Icon name="chevron-right" size={13} className="wf-tree-chevron" />
                  <Icon name={isOpen ? "folder-open" : "folder"} size={13} />
                  <span className="wf-row-name">{e.name}</span>
                </button>
                {isOpen ? renderChildren(e.path, depth + 1) : null}
              </div>
            );
          }
          return (
            <button
              type="button"
              className={rowClass}
              style={indent(depth)}
              title={e.path}
              key={e.path}
              onClick={() => onOpenFile(e.path)}
            >
              <Icon name="file" size={13} />
              <span className="wf-row-name">{e.name}</span>
              {e.size !== undefined ? <span className="wf-row-size">{formatFileSize(e.size)}</span> : null}
            </button>
          );
        })}
        {state.truncated && (limits[parentPath] ?? FIRST_LIMIT) < MAX_LIMIT ? (
          <button
            type="button"
            className="wf-more"
            style={{ marginLeft: `${BASE_INDENT + depth * INDENT_STEP}px` }}
            onClick={() => moreDir(parentPath)}
          >
            {t("更多")}
          </button>
        ) : null}
      </>
    );
  };

  return (
    <div className="wf-pane">
      <div className="wf-head">
        <span className="wf-title">{t("工作区文件")}</span>
        <label className="wf-toggle">
          <input
            type="checkbox"
            checked={hidden}
            onChange={(ev) => {
              const next = ev.target.checked;
              setHidden(next);
              // 隐藏项切换：清空全部 listing 与单目录 limit，保留展开集合按新 hidden 重拉。
              setDirs({});
              setLimits({});
              setRetries({});
            }}
          />
          <span>{t("显示隐藏项")}</span>
        </label>
      </div>
      <div className="wf-list" ref={listRef}>
        {renderChildren("", 0)}
      </div>
    </div>
  );
}
