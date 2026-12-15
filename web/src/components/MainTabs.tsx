import type { ReactNode } from "react";
import type { GitStatusInfo } from "../types";
import type { TabId, ThreadTabs } from "../utils/mainView";

/** 右侧面板开关用终端图标（>_ 提示符）：开关的是终端而非侧栏，侧栏式图标会误导；描边 1.5 与侧栏行内图标同口径，16px 方格，开合态由按钮 accent 色区分。 */
function TerminalIcon() {
  return (
    <svg
      viewBox="0 0 16 16"
      width="16"
      height="16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
      <path d="M5 6.5 L7 8.5 L5 10.5" />
      <line x1="8.5" y1="11" x2="11.5" y2="11" />
    </svg>
  );
}

// 主视图 Tab 动态化：Thread 固定单文档，改动单例，终端多开；只切中央内容，不动侧栏/底栏。
// 改动只能从底栏 git 状态创建，故这里没有改动的“新建”入口；+ 只新建终端。
export default function MainTabs({
  tabs,
  git,
  onActivate,
  onClose,
  onAddTerminal,
  canAddTerminal = true,
  rightPanelOpen = false,
  onToggleRightPanel,
  canToggleRightPanel = true,
}: {
  tabs: ThreadTabs;
  git: GitStatusInfo | null;
  onActivate: (id: TabId) => void;
  onClose: (id: TabId) => void;
  onAddTerminal: () => void;
  canAddTerminal?: boolean;
  // 右侧终端面板开关（宽屏才显示，样式见 styles.css）：开时编辑器同屏看终端，关时回纯主区。
  rightPanelOpen?: boolean;
  onToggleRightPanel?: () => void;
  canToggleRightPanel?: boolean;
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
        aria-current={active === id ? true : undefined}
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

  // 只作普通按钮组：无 tabpanel/aria-controls/方向键漫游，tablist/tab 是假 ARIA，
  // 补全需触及中央面板（各视图 id 与键盘焦点管理），成本远超本包；激活态改用 aria-current。
  return (
    <nav className="main-tabs" aria-label="主视图">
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
      {onToggleRightPanel ? (
        <button
          type="button"
          className={`main-tab-panel-toggle${rightPanelOpen ? " is-active" : ""}`}
          onClick={onToggleRightPanel}
          disabled={!canToggleRightPanel}
          aria-pressed={rightPanelOpen}
          title="右侧终端面板（宽屏）：与编辑器同屏看同一个终端"
          aria-label="右侧终端面板开关"
        >
          <TerminalIcon />
        </button>
      ) : null}
    </nav>
  );
}
