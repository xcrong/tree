import { Fragment, useEffect, useRef, useState, type ReactNode } from "react";
import {
  getGitFileDiff,
  gitCommit,
  gitConflict,
  gitDiscard,
  gitFileImageUrl,
  gitHunk,
  gitStage,
  gitUnstage,
  toErrorMessage,
  type GitConflictResolution,
} from "../../api/client";
import { usePolling } from "../../hooks/usePolling";
import { useT } from "../../i18n";
import { log } from "../../log";
import type { GitChange, GitChangesResult, GitFileDiff } from "../../types";
import { Icon } from "../icons";
import { useOpenFile } from "../openFile";
import { DiffBody } from "./DiffLines";
import {
  ConfirmBar,
  Hint,
  OpError,
  PaneResizer,
  StatPair,
  StatusGlyph,
  splitPath,
  useGitOp,
  useIsCompact,
} from "./shared";
import ui from "../ui.module.css";
import styles from "./git.module.css";

// 「更改」页：左提交面板 + 变更列表，右 diff 面板。
// 勾选批量暂存/丢弃、分组折叠、hunk 级暂存、冲突三按钮均按 crossh 口径。

const keyOf = (c: { path: string; staged: boolean }): string => `${c.staged ? "1" : "0"}:${c.path}`;

// 变更列表的目录树：按路径分段建 trie，目录在前、文件在后，各自按名字排序。
interface ChangeNode {
  name: string;
  path: string;
  dir: boolean;
  children: ChangeNode[];
  changes: GitChange[];
}

function buildChangeTree(changes: GitChange[]): ChangeNode[] {
  const root: ChangeNode = { name: "", path: "", dir: true, children: [], changes: [] };
  for (const c of changes) {
    const parts = c.path.split("/");
    let node = root;
    for (let i = 0; i < parts.length; i++) {
      const isDir = i < parts.length - 1;
      let next = node.children.find((ch) => ch.dir === isDir && ch.name === parts[i]);
      if (!next) {
        next = {
          name: parts[i],
          path: parts.slice(0, i + 1).join("/"),
          dir: isDir,
          children: [],
          changes: [],
        };
        node.children.push(next);
      }
      node = next;
    }
    node.changes.push(c);
  }
  const sort = (nodes: ChangeNode[]) => {
    nodes.sort((a, b) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1));
    for (const n of nodes) if (n.dir) sort(n.children);
  };
  sort(root.children);
  return root.children;
}

// 目录的勾选状态只由可操作文件派生：冲突文件（!）没有勾选框、也不参与批量暂存/丢弃；
// 目录 key 本身不进 checked 集合。目录显示的文件数仍算上冲突文件，与「全选」口径一致。
const fileKeysOf = (node: ChangeNode): string[] =>
  node.dir
    ? node.children.flatMap(fileKeysOf)
    : node.changes.filter((c) => c.status !== "!").map(keyOf);

const changeCountOf = (node: ChangeNode): number =>
  node.dir ? node.children.reduce((n, ch) => n + changeCountOf(ch), 0) : node.changes.length;

function TriCheck({
  checked,
  indeterminate,
  disabled,
  label,
  onChange,
}: {
  checked: boolean;
  indeterminate: boolean;
  disabled: boolean;
  label: string;
  onChange: () => void;
}) {
  const ref = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate;
  }, [indeterminate]);
  return (
    <input
      ref={ref}
      type="checkbox"
      className={styles.gvCheck}
      checked={checked}
      disabled={disabled}
      aria-label={label}
      onChange={onChange}
      onClick={(e) => e.stopPropagation()}
    />
  );
}

function SectionHeader({
  staged,
  count,
  collapsed,
  busy,
  onToggle,
  onSelectAll,
  onToggleStage,
}: {
  staged: boolean;
  count: number;
  collapsed: boolean;
  busy: boolean;
  onToggle: () => void;
  onSelectAll: () => void;
  onToggleStage: () => void;
}) {
  const t = useT();
  return (
    <div className={styles.gvSection}>
      <button type="button" className={styles.gvSectionToggle} aria-expanded={!collapsed} onClick={onToggle}>
        <Icon name={collapsed ? "chevron-right" : "chevron-down"} size={13} />
        <span className={staged ? `${styles.gvSectionLabel} ${styles.isStaged}` : styles.gvSectionLabel}>
          {staged ? t("已暂存更改 · {count}", { count }) : t("更改 · {count}", { count })}
        </span>
      </button>
      <button type="button" className={styles.gvLinkbtn} disabled={count === 0} onClick={onSelectAll}>
        {t("全选")}
      </button>
      <button type="button" className={styles.gvLinkbtn} disabled={count === 0 || busy} onClick={onToggleStage}>
        {staged ? t("取消暂存全部") : t("暂存全部")}
      </button>
    </div>
  );
}

export default function ChangesPage({
  threadId,
  changes,
  error: loadError,
  tick,
  wrap,
  onToggleWrap,
  paneWidth,
  onPaneWidth,
  onChanged,
}: {
  threadId: string;
  changes: GitChangesResult | null;
  error: string;
  tick: number;
  wrap: boolean;
  onToggleWrap: () => void;
  paneWidth: number;
  onPaneWidth: (w: number) => void;
  onChanged: () => void;
}) {
  const t = useT();
  const openCtx = useOpenFile();
  const compact = useIsCompact();
  const [message, setMessage] = useState("");
  const [filter, setFilter] = useState("");
  const [selectedKey, setSelectedKey] = useState("");
  const [checked, setChecked] = useState<ReadonlySet<string>>(() => new Set<string>());
  const [pendingDiscard, setPendingDiscard] = useState<readonly string[] | null>(null);
  const [stagedCollapsed, setStagedCollapsed] = useState(false);
  const [workingCollapsed, setWorkingCollapsed] = useState(false);
  const [collapsedDirs, setCollapsedDirs] = useState<ReadonlySet<string>>(() => new Set<string>());
  const [diff, setDiff] = useState<{ key: string; value?: GitFileDiff; error?: string } | null>(null);

  const { busy, opError, run } = useGitOp(threadId, onChanged);

    const all = changes?.changes ?? [];
    const truncated = changes?.truncated ?? false;
  const q = filter.trim().toLowerCase();
  const matches = (c: GitChange) =>
    q === "" || c.path.toLowerCase().includes(q) || (c.oldPath ?? "").toLowerCase().includes(q);
  const stagedAll = all.filter((c) => c.staged);
  const workingAll = all.filter((c) => !c.staged);
  // 冲突行单走解决按钮：批量暂存会把带冲突标记的内容直接标成已解决，丢弃也无效。
  const stageableWorking = workingAll.filter((c) => c.status !== "!");
  const stagedShown = stagedAll.filter(matches);
  const workingShown = workingAll.filter(matches);

  // 暂存/取消暂存后同一路径会换到另一侧：按路径兜底续选，diff 不因换侧而清空。
  const selectedKeyPath = selectedKey === "" ? "" : selectedKey.slice(2);
  const selectedEntry =
    all.find((c) => keyOf(c) === selectedKey) ??
    (selectedKeyPath === "" ? undefined : all.find((c) => c.path === selectedKeyPath)) ??
    null;
  const activeKey = selectedEntry ? keyOf(selectedEntry) : selectedKey;
  const selPath = selectedEntry?.path ?? "";
  const selStaged = selectedEntry?.staged ?? false;
  const selOrig = selectedEntry?.oldPath ?? "";
  const selStatus = selectedEntry?.status ?? "M";
  // 未跟踪与冲突文件没有可拆的 hunk，按 hunk 暂存对它们无意义，故不给按钮；
  // 已暂存的重命名反向 apply 会把整条重命名回滚（后端拒），同样不给按钮。
  const canHunk = selectedEntry !== null && selStatus !== "?" && selStatus !== "!";
  const renameStaged = selStaged && selStatus === "R";


  const visibleKeys = new Set(all.map(keyOf));
  const checkedKeys = [...checked].filter((k) => visibleKeys.has(k));
  const stageableWorkingPaths = new Set(stageableWorking.map((c) => c.path));
  const checkedWorking = checkedKeys
    .filter((k) => k.startsWith("0:"))
    .map((k) => k.slice(2))
    .filter((p) => stageableWorkingPaths.has(p));
  const checkedStaged = checkedKeys.filter((k) => k.startsWith("1:")).map((k) => k.slice(2));
  const checkedStagedEntries = stagedAll.filter((c) => checkedStaged.includes(c.path));

  // 选中文件差异：切文件、tick 变化（暂存/丢弃/手动刷新）即重拉，并 8s 跟进（页面隐藏不拉）。
  usePolling(selPath !== "", 8000, `${threadId}|${activeKey}|${tick}`, (current) => {
    if (selPath === "") return;
    const key = activeKey;
    getGitFileDiff(threadId, selPath, selStaged, selOrig === "" ? undefined : selOrig)
      .then((d) => {
        if (current()) setDiff({ key, value: d });
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.file_diff_failed", "文件差异加载失败 path=" + selPath, e);
        setDiff({ key, error: toErrorMessage(e) });
      });
  });

  // 勾选键含侧（0=工作区 1=索引）：文件换侧后要把勾选迁到新侧，否则旧侧 key 残留，
  // 文件换回来会被「幽灵复选」。在操作成功的回调里迁（render 期不看副作用，也不放进 effect）。
  const moveChecked = (fromSide: string, toSide: string, paths: string[]) => {
    setChecked((prev) => {
      const next = new Set(prev);
      let changed = false;
      for (const p of paths) {
        if (next.delete(`${fromSide}:${p}`)) {
          next.add(`${toSide}:${p}`);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  };
  const dropCheckedPath = (path: string) => {
    setChecked((prev) => {
      if (!prev.has(`0:${path}`) && !prev.has(`1:${path}`)) return prev;
      const next = new Set(prev);
      next.delete(`0:${path}`);
      next.delete(`1:${path}`);
      return next;
    });
  };
  const stagePaths = (paths: string[]) => {
    if (paths.length === 0) return;
    void run(async () => {
      await gitStage(threadId, paths);
      moveChecked("0", "1", paths);
    }, "git_view.stage_failed");
  };
  // 重命名（R/C）的暂存记录带 oldPath：取消暂存要同时带上源路径，否则旧路径的删除仍留在索引里。
  const unstageChanges = (list: GitChange[]) => {
    if (list.length === 0) return;
    const paths: string[] = [];
    for (const c of list) {
      paths.push(c.path);
      if (c.oldPath && c.oldPath !== c.path) paths.push(c.oldPath);
    }
    void run(async () => {
      await gitUnstage(threadId, paths);
      moveChecked("1", "0", list.map((c) => c.path));
    }, "git_view.unstage_failed");
  };
  const resolveConflict = (path: string, resolution: GitConflictResolution) => {
    void run(async () => {
      await gitConflict(threadId, path, resolution);
      dropCheckedPath(path);
    }, "git_view.conflict_failed");
  };

  const stagedCount = stagedAll.length;
  const blocker =
    stagedCount === 0
      ? t("请先暂存文件再提交")
      : message.trim() === ""
        ? t("请先输入提交信息")
        : "";
  const commit = () => {
    if (blocker !== "" || busy) return;
    void run(async () => {
      await gitCommit(threadId, message.trim());
      setMessage("");
      setChecked(new Set<string>());
    }, "git_view.commit_failed");
  };

  const toggleKeys = (keys: string[]) => {
    if (keys.length === 0) return;
    setChecked((prev) => {
      const next = new Set(prev);
      const allIn = keys.every((k) => next.has(k));
      for (const k of keys) {
        if (allIn) next.delete(k);
        else next.add(k);
      }
      return next;
    });
  };
  const toggleChecked = (key: string) => toggleKeys([key]);
  const toggleAllChecked = (list: GitChange[]) => toggleKeys(list.map(keyOf));
  const toggleDir = (key: string) => {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  // 冲突条左对齐到文件名列：行左 12 + lead14 + gap8 + check13 + gap8 + glyph14 + gap8 = 77；
  // 有缩进时每层再加 14px 缩进占位及其后 8px 的 flex gap。
  const conflictRow = (c: GitChange, depth: number) => (
    <div
      className={styles.gvConflict}
      role="group"
      aria-label={t("解决此冲突")}
      style={{ paddingLeft: 77 + (depth > 0 ? depth * 14 + 8 : 0) }}
    >
      <span className={styles.gvConflictTitle}>{t("解决此冲突")}</span>
      <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => resolveConflict(c.path, "ours")}>
        {t("使用当前版本")}
      </button>
      <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => resolveConflict(c.path, "theirs")}>
        {t("使用目标版本")}
      </button>
      <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => resolveConflict(c.path, "mark")}>
        {t("标记已解决")}
      </button>
    </div>
  );

  const renderRow = (c: GitChange, depth: number) => {
    const key = keyOf(c);
    const selected = key === activeKey;
    const { base } = splitPath(c.path);
    return (
      <Fragment key={key}>
        <div
          className={selected ? `${styles.gvRow} ${styles.gvChangeRow} ${styles.isSelected}` : `${styles.gvRow} ${styles.gvChangeRow}`}
          role="button"
          tabIndex={0}
          onClick={() => setSelectedKey(key)}
          onKeyDown={(e) => {
            // 行内有 checkbox 与暂存按钮：子控件冒泡上来的 Enter/Space 不能吞掉（preventDefault 会取消原生激活）。
            if (e.target !== e.currentTarget) return;
            if (e.key !== "Enter" && e.key !== " ") return;
            e.preventDefault();
            setSelectedKey(key);
          }}
        >
          {depth > 0 ? <span className={styles.gvTreeIndent} style={{ width: depth * 14 }} aria-hidden="true" /> : null}
          <span className={styles.gvTreeLead} aria-hidden="true" />
          {c.status !== "!" ? (
            <input
              type="checkbox"
              className={styles.gvCheck}
              checked={checkedKeys.includes(key)}
              aria-label={t("勾选 {path}", { path: c.path })}
              onChange={() => toggleChecked(key)}
              onClick={(e) => e.stopPropagation()}
            />
          ) : (
            <span className={styles.gvCheckSlot} aria-hidden="true" />
          )}
          <StatusGlyph status={c.status} />
          <span className={styles.gvChangeName} title={c.oldPath ? `${c.oldPath} → ${c.path}` : c.path}>
            <span className={styles.gvChangeBase}>{base}</span>
          </span>
          <StatPair insertions={c.insertions} deletions={c.deletions} />
          {openCtx ? (
            <button
              type="button"
              className={styles.gvRowBtn}
              title={t("查看文件")}
              aria-label={t("查看文件")}
              onClick={(e) => {
                e.stopPropagation();
                openCtx.openFile(c.path);
              }}
            >
              <Icon name="file" size={14} />
            </button>
          ) : null}
          {c.status !== "!" ? (
            <button
              type="button"
              className={styles.gvRowBtn}
              disabled={busy}
              title={c.staged ? t("取消暂存") : t("暂存更改")}
              aria-label={c.staged ? t("取消暂存") : t("暂存更改")}
              onClick={(e) => {
                e.stopPropagation();
                if (c.staged) unstageChanges([c]);
                else stagePaths([c.path]);
              }}
            >
              <Icon name={c.staged ? "minus" : "plus"} size={14} />
            </button>
          ) : null}
        </div>
        {selected && c.status === "!" ? conflictRow(c, depth) : null}
      </Fragment>
    );
  };

  // 目录节点：折叠状态按「侧:路径」记；筛选时强制展开且不可折叠，避免匹配文件藏在折叠目录里。
  const renderNode = (node: ChangeNode, side: "1" | "0", depth: number, filtering: boolean): ReactNode => {
    if (!node.dir) return node.changes.map((c) => renderRow(c, depth));
    const dirKey = `${side}:${node.path}`;
    const collapsed = !filtering && collapsedDirs.has(dirKey);
    const keys = fileKeysOf(node);
    const picked = keys.reduce((n, k) => n + (checkedKeys.includes(k) ? 1 : 0), 0);
    const allChecked = keys.length > 0 && picked === keys.length;
    return (
      <Fragment key={dirKey}>
        <div
          className={collapsed ? `${styles.gvRow} ${styles.gvTreeDir} ${styles.isCollapsed}` : `${styles.gvRow} ${styles.gvTreeDir}`}
          role={filtering ? undefined : "button"}
          tabIndex={filtering ? -1 : 0}
          aria-expanded={filtering ? undefined : !collapsed}
          onClick={filtering ? undefined : () => toggleDir(dirKey)}
          onKeyDown={
            filtering
              ? undefined
              : (e) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key !== "Enter" && e.key !== " ") return;
                  e.preventDefault();
                  toggleDir(dirKey);
                }
          }
        >
          {depth > 0 ? <span className={styles.gvTreeIndent} style={{ width: depth * 14 }} aria-hidden="true" /> : null}
          <span className={styles.gvTreeLead} aria-hidden="true">
            <Icon name={collapsed ? "chevron-right" : "chevron-down"} size={12} />
          </span>
          <TriCheck
            checked={allChecked}
            indeterminate={picked > 0 && !allChecked}
            disabled={keys.length === 0}
            label={t("勾选目录 {path}", { path: node.path })}
            onChange={() => toggleKeys(keys)}
          />
          <span className={styles.gvTreeIcon} aria-hidden="true">
            <Icon name={collapsed ? "folder" : "folder-open"} size={13} />
          </span>
          <span className={styles.gvTreeDirName} title={node.path}>
            {node.name}
          </span>
          <span className={styles.gvTreeDirCount}>{changeCountOf(node)}</span>
        </div>
        {collapsed ? null : node.children.map((ch) => renderNode(ch, side, depth + 1, filtering))}
      </Fragment>
    );
  };

  const renderList = () => {
    if (!changes) return <Hint text={t("加载中…")} />;
      if (all.length === 0) return <Hint text={truncated ? t("变更文件过多，列表已截断") : t("没有更改")} />;
    if (stagedShown.length === 0 && workingShown.length === 0) return <Hint text={t("没有匹配筛选的变更文件")} />;
    return (
      <div className={styles.gvList}>
        {truncated ? (
          <div className={styles.gvTruncated} role="status">
            {t("变更文件过多，列表已截断，仅显示前部分文件")}
          </div>
        ) : null}
        {/* 段头的计数与「全选/暂存全部」都按整段算（stagedAll/workingAll）：筛选只改可见行，
            「全部」若只动筛选子集，按钮文案就与实际作用范围不符。 */}
        <SectionHeader
          staged
          count={stagedAll.length}
          collapsed={stagedCollapsed}
          busy={busy}
          onToggle={() => setStagedCollapsed((v) => !v)}
          onSelectAll={() => toggleAllChecked(stagedAll)}
          onToggleStage={() => unstageChanges(stagedAll)}
        />
        {stagedCollapsed ? null : buildChangeTree(stagedShown).map((n) => renderNode(n, "1", 0, q !== ""))}
        <SectionHeader
          staged={false}
          count={workingAll.length}
          collapsed={workingCollapsed}
          busy={busy}
          onToggle={() => setWorkingCollapsed((v) => !v)}
          onSelectAll={() => toggleAllChecked(stageableWorking)}
          onToggleStage={() => stagePaths(stageableWorking.map((c) => c.path))}
        />
        {workingCollapsed ? null : buildChangeTree(workingShown).map((n) => renderNode(n, "0", 0, q !== ""))}
      </div>
    );
  };

  const listPane = (
    <div className={`${styles.gvPane} ${styles.gvPaneList}`} style={compact ? undefined : { width: paneWidth }}>
      <div className={styles.gvCommit}>
        <textarea
          className={styles.gvCommitInput}
          placeholder={t("输入提交信息")}
          aria-label={t("提交信息")}
          spellCheck={false}
          value={message}
          onChange={(e) => setMessage(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
              e.preventDefault();
              commit();
            }
          }}
        />
        <div className={styles.gvCommitActions}>
          <span className={styles.gvCommitBlocker} title={blocker}>
            {blocker}
          </span>
          <button
            type="button"
            className={`${ui.btnPrimary} ${styles.gvCommitBtn}`}
            disabled={blocker !== "" || busy}
            onClick={commit}
          >
            {stagedCount === 0 ? t("提交") : t("提交 {count} 个文件", { count: stagedCount })}
          </button>
        </div>
      </div>
      <OpError text={opError !== "" ? opError : loadError} />
      {checkedKeys.length > 0 ? (
        <div className={styles.gvSelbar}>
          <span className={styles.gvSelbarCount}>{t("已选 {count} 项", { count: checkedKeys.length })}</span>
          {checkedWorking.length > 0 ? (
            <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => stagePaths(checkedWorking)}>
              {t("暂存选中 {count} 个文件", { count: checkedWorking.length })}
            </button>
          ) : null}
          {checkedStagedEntries.length > 0 ? (
            <button type="button" className={styles.gvBtn} disabled={busy} onClick={() => unstageChanges(checkedStagedEntries)}>
              {t("取消暂存选中 {count} 个文件", { count: checkedStagedEntries.length })}
            </button>
          ) : null}
          {checkedWorking.length > 0 ? (
            <button
              type="button"
              className={`${styles.gvBtn} ${styles.isDanger}`}
              disabled={busy}
              onClick={() => setPendingDiscard(checkedWorking)}
            >
              {t("丢弃选中的工作区修改")}
            </button>
          ) : null}
          <button type="button" className={styles.gvBtn} onClick={() => setChecked(new Set())}>
            {t("清除选择")}
          </button>
        </div>
      ) : null}
      {pendingDiscard ? (
        <ConfirmBar
          title={t("丢弃 {count} 个工作区修改？", { count: pendingDiscard.length })}
          detail={t("此操作不可撤销，索引中的内容不会受到影响。")}
        >
          <button type="button" className={styles.gvBtn} onClick={() => setPendingDiscard(null)}>
            {t("取消")}
          </button>
          <button
            type="button"
            className={`${styles.gvBtn} ${styles.isDangerSolid}`}
            disabled={busy}
            onClick={() => {
              const paths = [...pendingDiscard];
              setPendingDiscard(null);
              void run(async () => {
                await gitDiscard(threadId, paths);
                for (const p of paths) dropCheckedPath(p);
              }, "git_view.discard_failed");
            }}
          >
            {t("丢弃修改")}
          </button>
        </ConfirmBar>
      ) : null}
      <div className={styles.gvFilter}>
        <input
          className={styles.gvInput}
          placeholder={t("筛选变更文件")}
          aria-label={t("筛选变更文件")}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && !e.nativeEvent.isComposing) setFilter("");
          }}
        />
      </div>
      {renderList()}
      {compact ? null : <PaneResizer width={paneWidth} onWidth={onPaneWidth} />}
    </div>
  );

  const diffValue = diff?.key === activeKey ? diff.value : undefined;
  const diffError = diff?.key === activeKey ? diff.error : undefined;
  const imageUrls = diffValue?.image
    ? {
        ...(diffValue.image.old
          ? {
              old: gitFileImageUrl(threadId, "old", selPath, selStaged, selOrig || undefined, diffValue.image.old.version),
            }
          : {}),
        ...(diffValue.image.new
          ? {
              new: gitFileImageUrl(threadId, "new", selPath, selStaged, selOrig || undefined, diffValue.image.new.version),
            }
          : {}),
      }
    : undefined;
  const hunkAction = canHunk && !renameStaged
    ? {
        label: selStaged ? t("取消暂存此 Hunk") : t("暂存此 Hunk"),
        disabled: busy,
        onAct: (index: number) => {
          void run(
            () =>
              gitHunk(threadId, {
                path: selPath,
                ...(selOrig !== "" ? { orig: selOrig } : {}),
                staged: selStaged,
                index,
              }),
            "git_view.hunk_failed",
          );
        },
      }
    : undefined;

  const diffPane = (
    <div className={`${styles.gvPane} ${styles.gvPaneDiff}`}>
      {selectedEntry ? (
        <>
          <div className={styles.gvToolbar}>
            {compact ? (
              <button
                type="button"
                className={styles.gvIconBtn}
                title={t("返回更改列表")}
                aria-label={t("返回更改列表")}
                onClick={() => setSelectedKey("")}
              >
                <Icon name="arrow-left" size={14} />
              </button>
            ) : null}
            <span className={styles.gvToolbarPath} title={selectedEntry.path}>
              {selectedEntry.path}
            </span>
            <StatusGlyph status={selStatus} />
            <span className={styles.gvToolbarTag}>{selStaged ? t("已暂存") : t("工作区")}</span>
            <StatPair insertions={selectedEntry.insertions} deletions={selectedEntry.deletions} />
            <span className={styles.gvToolbarSpacer} />
            <button
              type="button"
              className={wrap ? `${styles.gvIconBtn} ${styles.isActive}` : styles.gvIconBtn}
              title={t("折行")}
              aria-label={t("折行")}
              aria-pressed={wrap}
              onClick={onToggleWrap}
            >
              <Icon name="text-wrap" size={14} strokeWidth={2} />
            </button>
          </div>
          <DiffBody
            filePath={selectedEntry.path}
            file={diffValue}
            error={diffError}
            wrap={wrap}
            imageUrls={imageUrls}
            hunkAction={hunkAction}
            hunkTitle={
              !canHunk
                ? t("未跟踪或冲突文件无法按 Hunk 暂存")
                : renameStaged
                  ? t("重命名文件不支持按 Hunk 取消暂存")
                  : undefined
            }
          />
        </>
      ) : (
        <Hint text={t("选择一个文件以查看差异")} />
      )}
    </div>
  );

  return (
    <div className={styles.gvSplit}>
      {compact ? (
        selectedEntry ? (
          diffPane
        ) : (
          listPane
        )
      ) : (
        <>
          {listPane}
          {diffPane}
        </>
      )}
    </div>
  );
}
