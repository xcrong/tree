// 新建 Branch 的远端目录浏览器（folder picker 主路径）：浏览远端机器目录、路径补全/新建、有界搜索、最近目录。
import { Icon } from "./icons";
// 焦点陷阱 / Esc / 遮罩由 Dialog 原语负责；原生系统框（fs_pick）降级为弹窗里的备选按钮。
// 业务状态全走后端 API，不经 localStorage（最近目录落盘后端 recent-folders.json）。

import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from "react";
import Dialog from "./Dialog";
import { fsComplete, fsList, fsMkdir, fsRecent, fsSearch, pickNativeDir, toErrorMessage } from "../api/client";
import { useT } from "../i18n";
import { log } from "../log";
import type { FsCompleteResult, FsDirEntry, FsListResult, FsSearchResult } from "../types";
import ui from "./ui.module.css";
import shellStyles from "./shell.module.css";

type Mode = "browse" | "complete" | "search";

function pickMode(query: string): Mode {
  const q = query.trim();
  if (q === "") return "browse";
  // 含 / 或 ~ 或点开头 → 按路径补全；否则当作关键词在当前目录下搜索。
  return q.includes("/") || q.includes("~") || q.startsWith(".") ? "complete" : "search";
}

// 面包屑：家目录及子路径以 ~ 起头，家目录外以根起头。
function crumbsFor(path: string, home: string): { label: string; path: string }[] {
  if (!path) return [];
  const sep = path.includes("\\") && !path.includes("/") ? "\\" : "/";
  const root = sep === "\\" ? path.slice(0, 3) || "\\" : "/";
  const base = home && (path === home || path.startsWith(home + sep)) ? home : root;
  const items = [{ label: base === home ? "~" : base, path: base }];
  const rest = path.slice(base.length).split(sep).filter(Boolean);
  let cur = base;
  for (const seg of rest) {
    cur = cur === sep ? cur + seg : cur + sep + seg;
    items.push({ label: seg, path: cur });
  }
  return items;
}

function shortName(p: string): string {
  const parts = p.split(/[\\/]/).filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1] : p;
}

/** 目录行：点击进入该目录（folder picker 只列子目录）。 */
function DirRow({ entry, onOpen }: { entry: FsDirEntry; onOpen: (p: string) => void }) {
  return (
    <button type="button" className={shellStyles.fbRow} onClick={() => onOpen(entry.path)} title={entry.path}>
      <span className={shellStyles.fbRowName}>{entry.name}</span>
      <span className={shellStyles.fbRowArrow} aria-hidden="true"><Icon name="chevron-right" size={12} /></span>
    </button>
  );
}

export default function FolderBrowser({
  online,
  onClose,
  onSelect,
  onTemp,
}: {
  online: boolean;
  onClose: () => void;
  /** 选中目录（或原生框成功）时回调：父级建 Branch 并关闭弹窗。 */
  onSelect: (path: string) => void;
  /** 临时 Branch：不绑定目录，父级建 Branch 并关闭弹窗。 */
  onTemp: () => void;
}) {
  const t = useT();
  const inputRef = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const [currentPath, setCurrentPath] = useState("");
  const [hidden, setHidden] = useState(false);
  const [limit, setLimit] = useState(200);
  const [list, setList] = useState<FsListResult | null>(null);
  const [complete, setComplete] = useState<FsCompleteResult | null>(null);
  const [search, setSearch] = useState<FsSearchResult | null>(null);
  const [recent, setRecent] = useState<string[]>([]);
  const [listError, setListError] = useState("");
  const [queryError, setQueryError] = useState("");
  const [actionError, setActionError] = useState("");
  const [nativeError, setNativeError] = useState("");
  const [busy, setBusy] = useState(false);
  const [nativeBusy, setNativeBusy] = useState(false);

  const mode = pickMode(query);
  const trimmed = query.trim();

  // 浏览当前目录：path 空走家目录；hidden 开关与「更多」（加大 limit）都在此重拉。
  useEffect(() => {
    if (!online) return;
    const ctl = new AbortController();
    fsList(currentPath, hidden, limit, ctl.signal)
      .then((r) => {
        if (ctl.signal.aborted) return;
        setList(r);
        if (r.path !== currentPath) setCurrentPath(r.path);
        setListError("");
      })
      .catch((e) => {
        if (ctl.signal.aborted) return;
        log.warn("folder_browser.list_failed", "目录列表加载失败", e);
        setListError(toErrorMessage(e));
        setList(null);
      });
    return () => ctl.abort();
  }, [online, currentPath, hidden, limit]);

  // 最近目录：后端持久化，仅在打开时拉一次。
  useEffect(() => {
    if (!online) return;
    const ctl = new AbortController();
    fsRecent(ctl.signal)
      .then((r) => {
        if (!ctl.signal.aborted) setRecent(Array.isArray(r.folders) ? r.folders : []);
      })
      .catch((e) => {
        if (ctl.signal.aborted) return;
        log.warn("folder_browser.recent_failed", "最近目录加载失败", e);
      });
    return () => ctl.abort();
  }, [online]);

  // 输入模式：防抖 250ms；路径补全与有界搜索互斥（旧结果由 onChange 与渲染期模式门控清掉）。
  useEffect(() => {
    if (mode === "browse" || !online) return;
    const ctl = new AbortController();
    const timer = window.setTimeout(() => {
      const req = mode === "complete"
        ? fsComplete(trimmed, ctl.signal).then((r) => setComplete(r))
        : fsSearch(currentPath, trimmed, ctl.signal).then((r) => setSearch(r));
      req.catch((e) => {
        if (ctl.signal.aborted) return;
        log.warn("folder_browser.query_failed", "目录补全/搜索失败", e);
        setQueryError(toErrorMessage(e));
      });
    }, 250);
    return () => {
      window.clearTimeout(timer);
      ctl.abort();
    };
  }, [online, mode, trimmed, currentPath]);

  const goTo = useCallback((p: string) => {
    setQuery("");
    setComplete(null);
    setSearch(null);
    setQueryError("");
    setActionError("");
    setNativeError("");
    setCurrentPath(p);
  }, []);

  const handleMkdir = useCallback(async (p: string) => {
    if (busy || !p) return;
    setBusy(true);
    setActionError("");
    try {
      const r = await fsMkdir(p);
      goTo(r.path);
    } catch (e) {
      log.warn("folder_browser.mkdir_failed", "新建目录失败", e);
      setActionError(toErrorMessage(e));
    } finally {
      setBusy(false);
    }
  }, [busy, goTo]);

  // Enter 跳转：已存在路径直接进入；搜索模式进入首条命中。不存在的路径留给「新建 <path>」显式触发。
  const handleInputKeyDown = useCallback((e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Enter" || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return;
    e.preventDefault();
    if (mode === "complete" && complete?.exists) goTo(complete.path);
    else if (mode === "search" && search && search.entries.length > 0) goTo(search.entries[0].path);
  }, [mode, complete, search, goTo]);

  // 系统选择框降级按钮：成功即选用；501/失败在弹窗内显示一行错误，不关窗。
  const handleNative = useCallback(async () => {
    if (busy || nativeBusy) return;
    setNativeBusy(true);
    setNativeError("");
    try {
      const r = await pickNativeDir();
      if (r.cancelled || !r.path) return;
      onSelect(r.path);
    } catch (e) {
      log.warn("folder_browser.native_pick_failed", "系统选择框不可用", e);
      setNativeError(toErrorMessage(e));
    } finally {
      setNativeBusy(false);
    }
  }, [busy, nativeBusy, onSelect]);

  const shownList = online ? list : null;
  const shownComplete = online && mode === "complete" ? complete : null;
  const shownSearch = online && mode === "search" ? search : null;
  const shownPath = shownList?.path || currentPath;
  const crumbs = crumbsFor(shownPath, shownList?.home ?? "");
  const shownError = !online ? t("后端不可达") : nativeError || actionError || listError || (mode !== "browse" ? queryError : "");
  const isLoading = online && mode === "browse" && shownList === null && listError === "";

  return (
    <Dialog open onRequestClose={onClose} label={t("选择文件夹")} className={`${ui.dialog} ${shellStyles.fbPanel}`} initialFocusRef={inputRef}>
      <div className={shellStyles.fbHead}>
        <span className={shellStyles.fbTitle}>{t("选择文件夹")}</span>
        <button type="button" className={shellStyles.fbIconBtn} onClick={() => goTo(shownList?.parent || "")} disabled={!shownList?.parent || busy} title={t("上一级")} aria-label={t("上一级")}>↑</button>
        <button type="button" className={shellStyles.fbIconBtn} onClick={() => goTo(shownList?.home || "")} disabled={!shownList?.home || busy} title={t("主目录")} aria-label={t("主目录")}>~</button>
      </div>

      <nav className={shellStyles.fbCrumbs} aria-label={t("当前路径")}>
        {crumbs.map((c, i) => (
          <span className={shellStyles.fbCrumb} key={c.path}>
            {i > 0 && <span className={shellStyles.fbCrumbSep} aria-hidden="true">/</span>}
            <button type="button" className={shellStyles.fbCrumbBtn} onClick={() => goTo(c.path)} disabled={busy}>{c.label}</button>
          </span>
        ))}
      </nav>

      <div className={shellStyles.fbToolbar}>
        <input
          ref={inputRef}
          type="text"
          className={shellStyles.fbInput}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setComplete(null);
            setSearch(null);
            setQueryError("");
            setActionError("");
          }}
          onKeyDown={handleInputKeyDown}
          placeholder={t("输入路径或搜索目录")}
          aria-label={t("输入路径或搜索目录")}
          disabled={!online || busy}
        />
        <label className={shellStyles.fbToggle}>
          <input type="checkbox" checked={hidden} onChange={(e) => { setHidden(e.target.checked); setLimit(200); }} disabled={!online} />
          <span>{t("显示隐藏项")}</span>
        </label>
      </div>

      {recent.length > 0 && mode === "browse" && (
        <div className={shellStyles.fbRecent}>
          <div className={shellStyles.fbSectionTitle}>{t("最近目录")}</div>
          <div className={shellStyles.fbRecentList}>
            {recent.map((p) => (
              <button type="button" className={shellStyles.fbRecentItem} key={p} onClick={() => goTo(p)} title={p} disabled={busy}>
                {shortName(p)}
              </button>
            ))}
          </div>
        </div>
      )}

      {shownError !== "" && <div className={`${ui.setError} ${shellStyles.fbError}`} role="alert">{shownError}</div>}

      <div className={shellStyles.fbList} role="list">
        {isLoading ? (
          <div className={ui.setEmpty}>{t("加载中…")}</div>
        ) : mode === "browse" ? (
          <>
            {shownList?.entries.map((e) => <DirRow key={e.path} entry={e} onOpen={goTo} />)}
            {shownList && shownList.entries.length === 0 && listError === "" && (
              <div className={ui.setEmpty}>{t("暂无子目录")}</div>
            )}
            {shownList?.truncated && (
              <button
                type="button"
                className={shellStyles.fbMore}
                onClick={() => setLimit((n) => Math.min(2000, n + 200))}
                disabled={busy}
              >
                {t("更多")}
              </button>
            )}
          </>
        ) : mode === "complete" ? (
          <>
            {shownComplete && (shownComplete.exists ? (
              <button type="button" className={`${shellStyles.fbRow} ${shellStyles.fbRowSpecial}`} onClick={() => goTo(shownComplete.path)} disabled={busy}>
                <span className={shellStyles.fbRowName}>{t("进入 {path}", { path: shownComplete.path })}</span>
              </button>
            ) : (
              <button type="button" className={`${shellStyles.fbRow} ${shellStyles.fbRowSpecial}`} onClick={() => void handleMkdir(shownComplete.path)} disabled={busy}>
                <span className={shellStyles.fbRowName}>{busy ? t("建目录中…") : t("新建 {path}", { path: shownComplete.path })}</span>
              </button>
            ))}
            {shownComplete?.entries.map((e) => <DirRow key={e.path} entry={e} onOpen={goTo} />)}
            {shownComplete && shownComplete.truncated && <div className={shellStyles.fbHint}>{t("仅显示前 50 条补全")}</div>}
          </>
        ) : (
          <>
            {shownSearch?.entries.map((e) => <DirRow key={e.path} entry={e} onOpen={goTo} />)}
            {shownSearch && shownSearch.entries.length === 0 && <div className={ui.setEmpty}>{t("无匹配目录")}</div>}
            {shownSearch?.partial && <div className={shellStyles.fbHint}>{t("结果可能不完整，继续输入以缩小范围")}</div>}
          </>
        )}
      </div>

      <div className={shellStyles.fbFooter}>
        <div className={shellStyles.fbCurrent} title={shownPath}>{shownPath || t("加载中…")}</div>
        <div className={shellStyles.fbActions}>
          <button
            type="button"
            className={ui.btnPrimary}
            onClick={() => shownPath && onSelect(shownPath)}
            disabled={!online || !shownPath || busy}
          >
            {t("使用此文件夹")}
          </button>
          <button type="button" className={ui.btnGhost} onClick={onClose} disabled={busy || nativeBusy}>{t("取消")}</button>
          <button type="button" className={ui.btnGhost} onClick={onTemp} disabled={busy || nativeBusy}>{t("临时 Branch")}</button>
          <button type="button" className={ui.btnGhost} onClick={() => void handleNative()} disabled={busy || nativeBusy}>
            {nativeBusy ? t("等待系统选择…") : t("系统选择框…")}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
