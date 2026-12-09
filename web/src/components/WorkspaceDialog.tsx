// 工作区绑定弹窗：目录树选择为主、手填为兜底。
// 顶部 home/cwd 快捷入口（fsRoots 真实值，失败/为空隐藏）；
// 面包屑逐级回跳 + 子目录懒加载列表（fsList，有 hasChildren 才给展开箭头）；
// 点目录名进入即选定（当前目录高亮），底部“选择当前目录”返回绝对路径；
// 手填保留为 details 折叠区，绝对路径校验沿用旧逻辑。
// 样式复用 set-*/btn-*/dialog，不新起视觉体系；失败行内展示 {error} 原文。

import { useCallback, useEffect, useRef, useState } from "react";
import { getFsRoots, listFsDir, toErrorMessage, type FsDirEntry } from "../api/client";

function parentOf(p: string): string {
  if (p === "/" || p === "") return "/";
  const idx = p.replace(/\/+$/, "").lastIndexOf("/");
  if (idx <= 0) return "/";
  return p.slice(0, idx);
}

function joinChild(parent: string, name: string): string {
  return parent === "/" ? `/${name}` : `${parent}/${name}`;
}

function crumbsOf(path: string): { label: string; full: string }[] {
  if (!path.startsWith("/")) return [];
  const parts = path.split("/").filter((s) => s !== "");
  const out: { label: string; full: string }[] = [{ label: "/", full: "/" }];
  let acc = "";
  for (const seg of parts) {
    acc = acc === "" ? `/${seg}` : `${acc}/${seg}`;
    out.push({ label: seg, full: acc });
  }
  return out;
}

export default function WorkspaceDialog({
  initialPath = "",
  saving = false,
  error = "",
  confirmLabel = "保存",
  onConfirm,
  onCancel,
}: {
  initialPath?: string;
  saving?: boolean;
  error?: string;
  confirmLabel?: string;
  onConfirm: (path: string) => void;
  onCancel: () => void;
}) {
  const [roots, setRoots] = useState<{ home: string; cwd: string }>({ home: "", cwd: "" });
  const [current, setCurrent] = useState("");
  const [dirs, setDirs] = useState<FsDirEntry[]>([]);
  const [truncated, setTruncated] = useState(false);
  const [loading, setLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [manual, setManual] = useState(initialPath);
  const [localError, setLocalError] = useState("");
  const seq = useRef(0);

  useEffect(() => {
    setManual(initialPath);
    setLocalError("");
  }, [initialPath]);

  const loadInto = useCallback(async (target: string) => {
    const id = ++seq.current;
    setLoading(true);
    setListError("");
    try {
      const res = await listFsDir(target);
      if (seq.current !== id) return;
      setCurrent(res.path);
      setDirs(Array.isArray(res.dirs) ? res.dirs : []);
      setTruncated(!!res.truncated);
      setListError("");
    } catch (e) {
      if (seq.current !== id) return;
      // 失败停留在原目录：不改 current/dirs，行内展示 {error} 原文。
      setListError(toErrorMessage(e));
    } finally {
      if (seq.current === id) setLoading(false);
    }
  }, []);

  // 首次：取 roots 真实值定起点（initial 绝对路径优先，否则 home/cwd），再懒加载列表。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      let home = "";
      let cwd = "";
      try {
        const r = await getFsRoots();
        if (cancelled) return;
        home = typeof r.home === "string" ? r.home : "";
        cwd = typeof r.cwd === "string" ? r.cwd : "";
        setRoots({ home, cwd });
      } catch {
        if (cancelled) return;
        // roots 失败：按钮隐藏，起点回落到 initial/cwd 之一；离线文案走列表行内错误。
        setRoots({ home: "", cwd: "" });
      }
      if (cancelled) return;
      const start =
        initialPath.trim() !== "" && initialPath.trim().startsWith("/")
          ? initialPath.trim()
          : home !== ""
            ? home
            : cwd !== ""
              ? cwd
              : "";
      if (start === "") {
        setCurrent("");
        setDirs([]);
        setListError("目录服务不可用，可用下方手动输入");
        return;
      }
      await loadInto(start);
    })();
    return () => {
      cancelled = true;
    };
  }, [initialPath, loadInto]);

  const go = useCallback(
    (target: string) => {
      if (target === "" || target === current) return;
      void loadInto(target);
    },
    [current, loadInto],
  );

  const handleTreeConfirm = () => {
    const p = current.trim();
    if (p === "") {
      setLocalError("尚未选定目录");
      return;
    }
    if (!p.startsWith("/")) {
      setLocalError("须为绝对路径");
      return;
    }
    setLocalError("");
    onConfirm(p);
  };

  const handleManualConfirm = () => {
    const p = manual.trim();
    if (p === "") {
      setLocalError("路径为空");
      return;
    }
    if (!p.startsWith("/")) {
      setLocalError("须为绝对路径");
      return;
    }
    setLocalError("");
    onConfirm(p);
  };

  const showError = localError !== "" ? localError : error;
  const crumbs = crumbsOf(current);

  return (
    <div className="dialog-mask" onClick={onCancel}>
      <div
        className="dialog"
        role="dialog"
        aria-label="绑定工作区"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="set-wrap">
          <div className="set-head">
            <h3 className="set-h">绑定工作区</h3>
            <button className="btn-ghost" onClick={onCancel}>
              取消
            </button>
          </div>

          {(roots.home !== "" || roots.cwd !== "") && (
            <div className="set-row" aria-label="快捷入口">
              {roots.home !== "" && (
                <button className="btn-ghost" onClick={() => go(roots.home)} title={roots.home}>
                  home
                </button>
              )}
              {roots.cwd !== "" && (
                <button className="btn-ghost" onClick={() => go(roots.cwd)} title={roots.cwd}>
                  cwd
                </button>
              )}
            </div>
          )}

          <div className="set-form">
            <span className="set-label">当前目录</span>
            {current !== "" ? (
              <div className="set-row" aria-label="面包屑" style={{ rowGap: 2 }}>
                {crumbs.map((c, i) => (
                  <span key={c.full} style={{ display: "inline-flex", alignItems: "center", gap: 4 }}>
                    {i > 0 && <span className="set-meta">/</span>}
                    {i === crumbs.length - 1 ? (
                      <span className="set-mono" style={{ fontSize: 12, fontWeight: 700 }}>
                        {c.label}
                      </span>
                    ) : (
                      <button className="link" onClick={() => go(c.full)} title={c.full}>
                        {c.label}
                      </button>
                    )}
                  </span>
                ))}
              </div>
            ) : (
              <span className="set-meta">未选定</span>
            )}
            {current !== "" && (
              <span className="set-mono set-meta" style={{ fontSize: 11, wordBreak: "break-all" }}>
                {current}
              </span>
            )}
            {current !== "/" && current !== "" && (
              <div className="set-row">
                <button className="btn-ghost" onClick={() => go(parentOf(current))} disabled={loading}>
                  返回上级
                </button>
              </div>
            )}
          </div>

          <div className="set-list" aria-label="子目录">
            {loading && dirs.length === 0 ? (
              <div className="set-meta" role="status" style={{ padding: "6px 2px" }}>
                加载中…
              </div>
            ) : dirs.length === 0 ? (
              <div className="set-meta" style={{ padding: "6px 2px" }}>
                {listError !== "" ? "" : "无子目录"}
              </div>
            ) : (
              <ul className="set-picklist">
                {dirs.map((d) => (
                  <li key={d.name} className="set-pickrow">
                    <span
                      aria-hidden
                      style={{ width: 14, flexShrink: 0, color: "var(--dim)", visibility: d.hasChildren ? "visible" : "hidden" }}
                    >
                      ▸
                    </span>
                    <button
                      className="set-pickname"
                      onClick={() => go(joinChild(current, d.name))}
                      title={joinChild(current, d.name)}
                    >
                      {d.name}
                    </button>
                  </li>
                ))}
              </ul>
            )}
            {loading && dirs.length > 0 && (
              <div className="set-meta" role="status">
                加载中…
              </div>
            )}
            {listError !== "" && (
              <div className="set-error" role="alert">
                {listError}
              </div>
            )}
            {truncated && listError === "" && (
              <div className="set-hint">仅显示前 500 项，可手动输入精确路径</div>
            )}
          </div>

          <details>
            <summary className="set-models-sum">手动输入</summary>
            <div className="set-form" style={{ marginTop: 8 }}>
              <label className="set-field">
                绝对路径
                <input
                  className="set-input set-mono"
                  value={manual}
                  placeholder="/Users/你的用户名/path/to/repo"
                  onChange={(e) => setManual(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") handleManualConfirm();
                  }}
                />
              </label>
              <span className="set-hint">须为绝对路径，如 /Users/你的用户名/…；只绑一个目录</span>
              <div className="set-row">
                <button className="btn-ghost" onClick={() => setManual(current)} disabled={current === ""}>
                  填入当前目录
                </button>
                <button className="btn-ghost" onClick={handleManualConfirm} disabled={saving}>
                  使用该路径
                </button>
              </div>
            </div>
          </details>

          {showError !== "" && (
            <div className="set-error" role="alert">
              {showError}
            </div>
          )}
          <div className="set-row">
            <button
              className="btn-primary"
              disabled={saving || current === ""}
              onClick={handleTreeConfirm}
              title={current}
            >
              {saving ? "保存中…" : `选择当前目录·${confirmLabel}`}
            </button>
            <button className="btn-ghost" onClick={onCancel}>
              取消
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
