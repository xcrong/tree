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
// 目录树行基座（原 FilesPane.module.css .wf-row，颜色/底色/间距由状态在调用点叠加，避免工具类同属性冲突）。
const wfRowCls = "flex w-full cursor-pointer items-center rounded-sm border border-transparent px-2 text-left font-[inherit] text-xs transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:border-accent-line hover:bg-accent-soft";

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

function isAbsPath(path: string): boolean {
  return path.startsWith("/");
}

// 树的根：工作区（""）或用户家目录/临时目录下的绝对目录：
// 目录 chip 的绝对路径以它自身为根，绝对文件以父目录为根（只列该目录子树）。
function treeRoot(initialDir: string, selectedPath: string): string {
  if (isAbsPath(initialDir)) return initialDir;
  if (isAbsPath(selectedPath)) return parentDir(selectedPath);
  return "";
}

// path 相对 root 的逐级前缀（不含 root 自身）；不在 root 的树上（绝对/相对混用）回 null。
function ancestorPathsUnder(path: string, root: string): string[] | null {
  if (path === "") return [];
  if (root === "") return isAbsPath(path) ? null : ancestorPaths(path);
  if (path === root) return [];
  if (!path.startsWith(`${root}/`)) return null;
  const out: string[] = [];
  let cur = root;
  for (const seg of path.slice(root.length + 1).split("/")) {
    cur = `${cur}/${seg}`;
    out.push(cur);
  }
  return out;
}

// 文件路径的父目录："a/b/c.txt" → "a/b"；根下文件 → ""。
function parentDir(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx < 0 ? "" : path.slice(0, idx);
}

// 隐藏目录/文件（含点号段）默认打开隐藏项，免得目标行根本不在列表里。
function hasDotSegment(path: string): boolean {
  return path.split("/").some((s) => s.startsWith("."));
}

// 根恒可见；只有祖先全部展开的目录才发请求并渲染其子行（绝对根只收其子树内的路径）。
function visibleDirs(expanded: readonly string[], root: string): string[] {
  const set = new Set(expanded);
  const rest = [...set].filter((p) => {
    if (p === root) return false;
    const ancestors = ancestorPathsUnder(p, root);
    return ancestors !== null && ancestors.every((a) => set.has(a));
  });
  return [root, ...rest];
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

// 工作区只读目录树（相对 Thread 工作区根，或家目录/临时目录下的绝对路径）：每个可见目录各自一份 listing，
// 展开懒加载、收起释放子树、超限「更多」单目录递增、失败行可重试；
// 点文件交给 onOpenFile；initialDir 定位目录行，selectedPath 高亮并定位文件行。
export default function WorkspaceFiles({
  threadId,
  initialDir = "",
  selectedPath = "",
  onOpenFile,
}: {
  threadId: string;
  /** 目录 chip 打开时指向的目录（相对工作区根或允许的绝对路径）；自动展开其各级祖先并滚动高亮该行。 */
  initialDir?: string;
  /** 当前预览的文件路径；自动展开其父目录各级祖先（不含文件自身），高亮并滚动到该文件行。 */
  selectedPath?: string;
  onOpenFile: (path: string, line?: number) => void;
}) {
  const t = useT();
  const root = treeRoot(initialDir, selectedPath);
  // 落点是隐藏目录/文件（或文件名含点号段）时默认打开隐藏项，免得目标行根本不在列表里。
  const [hidden, setHidden] = useState(() => hasDotSegment(initialDir) || hasDotSegment(selectedPath));
  const [expanded, setExpanded] = useState<string[]>(() => [
    ...new Set([
      ...(ancestorPathsUnder(initialDir, root) ?? []),
      ...(ancestorPathsUnder(parentDir(selectedPath), root) ?? []),
    ]),
  ]);
  const [dirs, setDirs] = useState<Record<string, DirState>>({});
  const [limits, setLimits] = useState<Record<string, number>>({});
  const [retries, setRetries] = useState<Record<string, number>>({});
  const listRef = useRef<HTMLDivElement>(null);
  const issuedRef = useRef(new Map<string, FetchSpec>());
  const controllersRef = useRef(new Map<string, AbortController>());
  const scrolledDirRef = useRef(false);
  const scrolledFileRef = useRef("");

  // 目标变化时渲染期补展开（React「props 变化时调整 state」式，不在 effect 里同步 setState）：
  // 只并父目录祖先，绝不把 selectedPath 自身加进 expanded，免得发 /fs?path=<file> 的错请求。
  const targetKey = `${initialDir}\n${selectedPath}`;
  const [seenTarget, setSeenTarget] = useState(targetKey);
  if (seenTarget !== targetKey) {
    setSeenTarget(targetKey);
    const nextRoot = treeRoot(initialDir, selectedPath);
    const ancestors = [
      ...(ancestorPathsUnder(initialDir, nextRoot) ?? []),
      ...(ancestorPathsUnder(parentDir(selectedPath), nextRoot) ?? []),
    ];
    setExpanded((prev) => [...new Set([...prev, ...ancestors])]);
    if (hasDotSegment(initialDir) || hasDotSegment(selectedPath)) setHidden(true);
  }

  const visible = useMemo(() => visibleDirs(expanded, root), [expanded, root]);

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

  // initialDir 目录的 listing 就绪后，把那一行滚到可视区（只滚一次）；根自身不是行。
  useEffect(() => {
    if (initialDir === "" || initialDir === root || scrolledDirRef.current) return;
    const state = dirs[initialDir];
    if (state === undefined || state.status !== "ready") return;
    const nodes = listRef.current?.querySelectorAll<HTMLElement>("[data-path]");
    const row = nodes ? [...nodes].find((n) => n.dataset.path === initialDir) : undefined;
    if (!row) return;
    row.scrollIntoView({ block: "nearest" });
    scrolledDirRef.current = true;
  }, [dirs, initialDir, root]);

  // selectedPath 父目录 listing 就绪后滚到该文件行（按 path 记一次，同路径换行不重复滚）。
  useEffect(() => {
    if (selectedPath === "" || scrolledFileRef.current === selectedPath) return;
    const state = dirs[parentDir(selectedPath)];
    if (state === undefined || state.status !== "ready") return;
    const nodes = listRef.current?.querySelectorAll<HTMLElement>("[data-path]");
    const row = nodes ? [...nodes].find((n) => n.dataset.path === selectedPath) : undefined;
    if (!row) return;
    row.scrollIntoView({ block: "nearest" });
    scrolledFileRef.current = selectedPath;
  }, [dirs, selectedPath]);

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
        <div className="px-2 py-1 text-xs text-dim" style={indent(depth)}>
          {t("加载中…")}
        </div>
      );
    }
    if (state.status === "error") {
      return (
        <button
          type="button"
          className={`${wfRowCls} gap-2 bg-danger-bg py-1 text-danger`}
          style={indent(depth)}
          title={t("重试")}
          onClick={() => retryDir(parentPath)}
        >
          <Icon name="refresh" size={13} />
          <span className="min-w-0 flex-[1_1_auto] truncate">{state.error}</span>
          <span className="ml-2 flex-none rounded-sm border border-line px-2 py-px text-2xs text-accent">{t("重试")}</span>
        </button>
      );
    }
    if (state.entries.length === 0) {
      return (
        <div className="px-2 py-1 text-xs text-dim" style={indent(depth)}>
          {t("此目录为空")}
        </div>
      );
    }
    return (
      <>
        {state.entries.map((e) => {
          const rowClass = `${wfRowCls} gap-1 py-[6px] ${e.hidden ? "text-dim" : "text-ink"} ${e.path === initialDir ? "bg-accent-soft shadow-[inset_2px_0_0_var(--tree-accent)]" : "bg-transparent"}`;
          if (e.isDir) {
            const isOpen = expanded.includes(e.path);
            return (
              <div key={e.path}>
                <button
                  type="button"
                  className={rowClass}
                  style={indent(depth)}
                  data-path={e.path}
                  title={e.path}
                  aria-expanded={isOpen}
                  onClick={() => toggleDir(e.path)}
                >
                  <Icon name="chevron-right" size={13} className={`flex-none text-dim transition-transform duration-[var(--tree-duration)] ease-[var(--tree-ease)] ${isOpen ? "rotate-90" : ""}`} />
                  <Icon name={isOpen ? "folder-open" : "folder"} size={13} />
                  <span className="min-w-0 flex-[1_1_auto] truncate">{e.name}</span>
                </button>
                {isOpen ? renderChildren(e.path, depth + 1) : null}
              </div>
            );
          }
          const isCurrent = e.path === selectedPath;
          return (
            <button
              type="button"
              className={`${wfRowCls} gap-2 py-[6px] ${e.hidden ? "text-dim" : "text-ink"} ${isCurrent ? "bg-accent-soft font-semibold shadow-[inset_2px_0_0_var(--tree-accent)]" : "bg-transparent"}`}
              style={indent(depth)}
              data-path={e.path}
              title={e.path}
              aria-current={isCurrent ? true : undefined}
              key={e.path}
              onClick={() => onOpenFile(e.path)}
            >
              <Icon name="file" size={13} />
              <span className="min-w-0 flex-[1_1_auto] truncate">{e.name}</span>
              {e.size !== undefined ? <span className="flex-none font-mono text-2xs text-dim tabular-nums">{formatFileSize(e.size)}</span> : null}
            </button>
          );
        })}
        {state.truncated && (limits[parentPath] ?? FIRST_LIMIT) < MAX_LIMIT ? (
          <button
            type="button"
            className="cursor-pointer self-start rounded-md border border-line bg-transparent px-3 py-1 font-[inherit] text-xs text-accent transition-colors duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:bg-accent-soft"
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
    <div className="flex h-full min-h-0 flex-1 flex-col gap-2 p-2 max-[720px]:p-1">
      <div className="flex flex-none flex-wrap items-center gap-2">
        <span className="flex-[1_1_auto] text-sm font-semibold text-ink">{t("工作区文件")}</span>
        <label className="inline-flex flex-none cursor-pointer items-center gap-1 text-xs whitespace-nowrap text-dim">
          <input
            className="accent-[var(--tree-accent)]"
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
      <div className="flex min-h-0 flex-1 flex-col gap-[2px] overflow-y-auto rounded-md border border-line p-1 [overscroll-behavior:contain]" ref={listRef}>
        {renderChildren(root, 0)}
      </div>
    </div>
  );
}
