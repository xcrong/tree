import { useEffect, useState, type ReactNode } from "react";
import { useT } from "../i18n";
import type { GitStatusInfo } from "../types";
import { Icon } from "./icons";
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
  const t = useT();
  // 全屏钮：整页进浏览器全屏（文档根元素）；状态只听 fullscreenchange 同步，Esc/系统手势退出也跟随，不乐观置态。
  const [isFullscreen, setIsFullscreen] = useState(() => document.fullscreenElement != null);
  useEffect(() => {
    const sync = () => setIsFullscreen(document.fullscreenElement != null);
    document.addEventListener("fullscreenchange", sync);
    return () => document.removeEventListener("fullscreenchange", sync);
  }, []);
  const toggleFullscreen = () => {
    if (document.fullscreenElement) void document.exitFullscreen().catch(() => undefined);
    else if (typeof document.documentElement.requestFullscreen === "function")
      void document.documentElement.requestFullscreen().catch(() => undefined);
  };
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
          title={t("关闭{label}", { label })}
          aria-label={t("关闭{label}", { label })}
        >
          <Icon name="close" />
        </button>
      ) : null}
    </div>
  );

  // 只作普通按钮组：无 tabpanel/aria-controls/方向键漫游，tablist/tab 是假 ARIA，
  // 补全需触及中央面板（各视图 id 与键盘焦点管理），成本远超本包；激活态改用 aria-current。
  return (
    <nav className="main-tabs" aria-label={t("主视图")}>
      {renderTab("thread", t("Thread"), false)}
      {tabs.diff ? renderTab("diff", t("Git"), true, diffStat) : null}
      {/* 多终端 Tab 各是独立 shell（实例键 tab:terminal:N，后端按 slot 分实例）；标题按当前位置编号。 */}
      {tabs.terminals.map((id, i) => renderTab(id, i === 0 ? t("终端") : t("终端 {n}", { n: i + 1 }), true))}
      <button
        type="button"
        className="main-tab-add"
        onClick={onAddTerminal}
        disabled={!canAddTerminal}
        title={t("新建终端")}
        aria-label={t("新建终端")}
      >
        <Icon name="plus" />
      </button>
      {/* 右侧钮组整体靠右：组级 auto 边距与单钮渲染无关，终端钮/全屏钮任一不渲染另一钮仍贴右端 */}
      <div className="main-tabs-actions">
        {document.fullscreenEnabled ? (
          <button
            type="button"
            className={`main-tab-fullscreen-toggle${isFullscreen ? " is-active" : ""}`}
            onClick={toggleFullscreen}
            aria-pressed={isFullscreen}
            title={isFullscreen ? t("退出全屏") : t("全屏")}
            aria-label={isFullscreen ? t("退出全屏") : t("全屏")}
          >
            <Icon name={isFullscreen ? "minimize" : "maximize"} strokeWidth={2} />
          </button>
        ) : null}
        {onToggleRightPanel ? (
          <button
            type="button"
            className={`main-tab-panel-toggle${rightPanelOpen ? " is-active" : ""}`}
            onClick={onToggleRightPanel}
            disabled={!canToggleRightPanel}
            aria-pressed={rightPanelOpen}
            title={t("右侧终端面板（宽屏 ≥1500px 可见）：与编辑器同屏看终端")}
            aria-label={t("右侧终端面板开关")}
          >
            <Icon name="terminal" />
          </button>
        ) : null}
      </div>
    </nav>
  );
}
