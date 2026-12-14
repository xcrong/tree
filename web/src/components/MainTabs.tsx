import type { ReactNode } from "react";
import type { GitStatusInfo } from "../types";
import type { TabId, ThreadTabs } from "../utils/mainView";

// 主视图 Tab 动态化：Thread 固定单文档，改动单例，终端多开；只切中央内容，不动侧栏/底栏。
// 改动只能从底栏 git 状态创建，故这里没有改动的“新建”入口；+ 只新建终端。
export default function MainTabs({
  tabs,
  git,
  onActivate,
  onClose,
  onAddTerminal,
  canAddTerminal = true,
}: {
  tabs: ThreadTabs;
  git: GitStatusInfo | null;
  onActivate: (id: TabId) => void;
  onClose: (id: TabId) => void;
  onAddTerminal: () => void;
  canAddTerminal?: boolean;
}) {
  const active = tabs.active;
  const dirty = !!git?.isGit && !!git.dirty;
  const ins = git?.insertions ?? 0;
  const del = git?.deletions ?? 0;
  const untracked = git?.untracked ?? 0;
  const diffStat: ReactNode | null = dirty ? (
    <span className="main-tab-stat">
      {ins + del > 0 ? (
        <>
          <span className="git-add">+{ins}</span>
          <span className="git-del">−{del}</span>
        </>
      ) : (
        <span className="main-tab-untracked">?{untracked}</span>
      )}
    </span>
  ) : null;

  const renderTab = (id: TabId, label: string, closable: boolean, extra?: ReactNode) => (
    <div className="main-tab-wrap" key={id}>
      <button
        type="button"
        role="tab"
        aria-selected={active === id}
        className={`main-tab${active === id ? " is-active" : ""}`}
        onClick={() => onActivate(id)}
      >
        {label}
        {extra}
      </button>
      {closable ? (
        <button
          type="button"
          className="main-tab-close"
          onClick={() => onClose(id)}
          title={`关闭${label}`}
          aria-label={`关闭${label}`}
        >
          ×
        </button>
      ) : null}
    </div>
  );

  return (
    <nav className="main-tabs" role="tablist" aria-label="主视图">
      {renderTab("thread", "Thread", false)}
      {tabs.diff ? renderTab("diff", "改动", true, diffStat) : null}
      {/* 多终端 Tab 只是同一 Thread PTY 的多个 attach（后端一 threadId 一条常驻 shell），
          不是独立 shell；关闭只摘掉本端连接，标题按当前位置编号。 */}
      {tabs.terminals.map((id, i) => renderTab(id, i === 0 ? "终端" : `终端 ${i + 1}`, true))}
      <button
        type="button"
        className="main-tab-add"
        onClick={onAddTerminal}
        disabled={!canAddTerminal}
        title="新建终端（当前 Thread的同一个 shell）"
        aria-label="新建终端"
      >
        +
      </button>
    </nav>
  );
}
