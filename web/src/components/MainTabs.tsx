import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useEscapeKey } from "../hooks/useEscapeKey";
import { useT } from "../i18n";
import type { GitStatusInfo } from "../types";
import { Icon } from "./icons";
import type { TabId, ThreadTabs } from "../utils/mainView";
import { shell } from "./shellClasses";

// 主视图 Tab 动态化：Thread 固定单文档，改动/文件分栏单例，终端多开；只切中央内容，不动侧栏/底栏。
// 改动只能从底栏 git 状态创建；文件分栏与终端由 ＋ 菜单、路径 chip、diff 入口打开。
export default function MainTabs({
  tabs,
  git,
  onActivate,
  onClose,
  onAddTerminal,
  onOpenFiles,
  canAddTerminal = true,
  threadOnly = false,
  rightPanelOpen = false,
  onToggleRightPanel,
  canToggleRightPanel = true,
}: {
  tabs: ThreadTabs;
  git: GitStatusInfo | null;
  onActivate: (id: TabId) => void;
  onClose: (id: TabId) => void;
  onAddTerminal: () => void;
  onOpenFiles: () => void;
  canAddTerminal?: boolean;
  /** Super Tree 无 Branch/workspace：只藏 diff/files Tab 与 ＋ 菜单的「文件」项；终端 Tab/＋ 菜单/右面板开关照常可用。 */
  threadOnly?: boolean;
  // 右侧终端面板开关（宽屏才显示，样式见 styles.css）：开时编辑器同屏看终端，关时回纯主区。
  rightPanelOpen?: boolean;
  onToggleRightPanel?: () => void;
  canToggleRightPanel?: boolean;
}) {
  const t = useT();
  // ＋ 新建菜单：与 Tab 栏同源的轻量菜单，外点/Esc/焦点移出即收起，方向键在菜单项间漫游。
  const [menuOpen, setMenuOpen] = useState(false);
  // 无选中 Thread 时菜单派生为收起，不靠 effect 补置态。
  const effectiveOpen = menuOpen && canAddTerminal;
  const addWrapRef = useRef<HTMLDivElement>(null);
  const focusFirstRef = useRef(false);
  useEscapeKey(effectiveOpen, () => {
    setMenuOpen(false);
    addWrapRef.current?.querySelector<HTMLButtonElement>("button[aria-haspopup=\"menu\"]")?.focus();
  });
  useEffect(() => {
    if (effectiveOpen && focusFirstRef.current) {
      focusFirstRef.current = false;
      addWrapRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
    }
  }, [effectiveOpen]);
  useEffect(() => {
    if (!effectiveOpen) return;
    const onDown = (e: MouseEvent) => {
      if (e.target instanceof Node && !addWrapRef.current?.contains(e.target)) setMenuOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [effectiveOpen]);
  const onMenuKeyDown = (e: KeyboardEvent) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const items = [...(addWrapRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') ?? [])];
    if (items.length === 0) return;
    e.preventDefault();
    const cur = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = e.key === "ArrowDown" ? (cur + 1) % items.length : cur <= 0 ? items.length - 1 : cur - 1;
    items[next].focus();
  };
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
    <span className={shell.mainTabStat}>
      {ins + del > 0 ? (
        <>
          <span className="text-ok">+{ins}</span>
          <span className="text-danger">−{del}</span>
        </>
      ) : (
        <span className={shell.mainTabUntracked}>?{untracked}</span>
      )}
    </span>
  ) : null;

  const renderTab = (id: TabId, label: string, closable: boolean, extra?: ReactNode) => (
    <div className={shell.mainTabWrap} key={id}>
      <button
        type="button"
        aria-current={active === id ? true : undefined}
        className={`${shell.mainTab}${active === id ? ` ${shell.isActive}` : ""}`}
        onClick={() => onActivate(id)}
      >
        {label}
        {extra}
      </button>
      {closable ? (
        <button
          type="button"
          className={shell.mainTabClose}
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
    <nav className={shell.mainTabs} aria-label={t("主视图")}>
      {renderTab("thread", t("Thread"), false)}
      {!threadOnly && tabs.diff ? renderTab("diff", t("Git"), true, diffStat) : null}
      {!threadOnly && tabs.files ? renderTab("files", t("文件"), true) : null}
      {/* 多终端 Tab 各是独立 shell（实例键 tab:terminal:N，后端按 slot 分实例）；标题按当前位置编号。 */}
      {tabs.terminals.map((id, i) => renderTab(id, i === 0 ? t("终端") : t("终端 {n}", { n: i + 1 }), true))}
      <div
        className="relative z-30 inline-flex items-stretch"
        ref={addWrapRef}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setMenuOpen(false);
        }}
      >
        <button
          type="button"
          className="cursor-pointer border-none bg-transparent px-3 py-2 text-lg leading-none text-dim transition hover:bg-hover hover:text-ink disabled:cursor-default disabled:bg-transparent disabled:opacity-45 aria-expanded:bg-hover aria-expanded:text-ink max-[720px]:min-h-11 max-[720px]:min-w-11 max-[720px]:shrink-0"
          onClick={() => setMenuOpen((o) => !o)}
          onKeyDown={(e) => {
            if (e.key !== "ArrowDown") return;
            e.preventDefault();
            if (effectiveOpen) {
              addWrapRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
            } else {
              focusFirstRef.current = true;
              setMenuOpen(true);
            }
          }}
          disabled={!canAddTerminal}
          aria-haspopup="menu"
          aria-expanded={effectiveOpen}
          title={t("新建或浏览")}
          aria-label={t("新建或浏览")}
        >
          <Icon name="plus" />
        </button>
        {effectiveOpen ? (
          <div className="absolute top-[calc(100%+var(--tree-space-1))] left-0 z-31 flex min-w-[180px] flex-col rounded-lg border border-line bg-panel p-1 shadow-lg animate-[add-menu-in_var(--tree-duration)_var(--tree-ease)]" role="menu" aria-label={t("新建或浏览")} onKeyDown={onMenuKeyDown}>
            <button
              type="button"
              role="menuitem"
              className="flex w-full cursor-pointer items-center gap-2 rounded-sm border-none bg-transparent px-3 py-2 text-left font-[inherit] text-sm leading-normal text-ink transition hover:bg-accent-soft hover:text-accent focus-visible:bg-accent-soft focus-visible:text-accent focus-visible:outline-none"
              onClick={() => {
                setMenuOpen(false);
                onAddTerminal();
              }}
            >
              <Icon name="terminal" size={15} />
              <span>{t("终端")}</span>
            </button>
            {!threadOnly && (
              <button
                type="button"
                role="menuitem"
                className="flex w-full cursor-pointer items-center gap-2 rounded-sm border-none bg-transparent px-3 py-2 text-left font-[inherit] text-sm leading-normal text-ink transition hover:bg-accent-soft hover:text-accent focus-visible:bg-accent-soft focus-visible:text-accent focus-visible:outline-none"
                onClick={() => {
                  setMenuOpen(false);
                  onOpenFiles();
                }}
              >
                <Icon name="folder" size={15} />
                <span>{t("文件")}</span>
              </button>
            )}
          </div>
        ) : null}
      </div>
      {/* 右侧钮组整体靠右：组级 auto 边距与单钮渲染无关，终端钮/全屏钮任一不渲染另一钮仍贴右端 */}
      <div className={shell.mainTabsActions}>
        {document.fullscreenEnabled ? (
          <button
            type="button"
            className={`${shell.mainTabFullscreenToggle}${isFullscreen ? ` ${shell.isActive}` : ""}`}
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
            className={`${shell.mainTabPanelToggle}${rightPanelOpen ? ` ${shell.isActive}` : ""}`}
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
