// 壳层域 Tailwind 常量（原 shell.module.css 555 行迁入，module 文件已删）。
// 键名与旧 CSS Module 驼峰键一致，调用点只换 import 来源（同 primitives 的 ui 口径）。
// 每个值首词是原 kebab 类名标记：只作 DOM 查询钩子（closest/querySelector）与
// 上下文变体的锚点（[.tree-row:hover_&]、[&.active] 等），本身不带任何样式；
// 全部视觉声明都是其后的 Tailwind 工具类，取值经 @theme inline 映射到 --tree-*
// token（styles/tailwind.css），深浅模式自动跟随。状态类（active/isFailed 等）
// 是纯标记，样式写在基座常量的 [&.标记] 变体里。
// 个别工具类带 !：与 ui 原语/同元素另一常量同特异度时，Tailwind 生成顺序
// （按属性与类名排序）会翻掉原 CSS 的后写胜出，! 把原级联钉死。
// keyframes（popover-*-in / thread-enter / panel-enter / block-pulse）
// 在 styles/tailwind.css 末尾。
export const shell = {
  app:
    "app grid [--panel-track:0px] [transition:--panel-track_200ms_ease] " +
    "grid-cols-[var(--tree-sidebar-width,_260px)_1fr_var(--panel-track)] grid-rows-[1fr_36px] h-dvh " +
    "[&:has(.right-panel-resizer.dragging)]:transition-none " +
    "[&.collapsed]:grid-cols-[48px_1fr_var(--panel-track)] " +
    "[&.panel-open]:[--panel-track:var(--tree-panel-width,_440px)] " +
    "max-[1499px]:[&.panel-open]:grid-cols-[var(--tree-sidebar-width,_260px)_1fr] " +
    "max-[1499px]:[&.collapsed.panel-open]:grid-cols-[48px_1fr] max-[720px]:grid-cols-[1fr] " +
    "max-[720px]:grid-rows-[1fr_auto] max-[720px]:[&.collapsed]:grid-cols-[1fr]! " +
    "max-[720px]:[&.panel-open]:grid-cols-[1fr]! " +
    "max-[720px]:[&.collapsed.panel-open]:grid-cols-[1fr]!",
  sidebar:
    "sidebar col-start-1 row-start-1 border-r border-r-line bg-panel flex flex-col min-h-0 min-w-0 " +
    "relative [.app.collapsed_&]:items-center [.app.collapsed_&]:pt-3 max-[720px]:fixed " +
    "max-[720px]:top-0 max-[720px]:bottom-0 max-[720px]:left-0 max-[720px]:w-[min(86vw,_340px)] " +
    "max-[720px]:z-45 max-[720px]:[transform:translateX(-105%)] max-[720px]:invisible " +
    "max-[720px]:[transition:transform_0.18s_ease,_visibility_0s_linear_0.18s] max-[720px]:shadow-lg " +
    "max-[720px]:[.app:not(.collapsed)_&]:transform-none max-[720px]:[.app:not(.collapsed)_&]:visible " +
    "max-[720px]:[.app:not(.collapsed)_&]:[transition:transform_0.18s_ease]",
  sidebarResizer:
    "sidebar-resizer absolute top-0 bottom-0 -right-1 w-[9px] cursor-ew-resize touch-none z-5 " +
    "after:content-[''] after:absolute after:top-0 after:bottom-0 after:left-[3px] after:w-[3px] " +
    "after:bg-transparent after:transition-[background-color] after:duration-[var(--tree-duration)] " +
    "after:ease-[var(--tree-ease)] hover:after:bg-accent [&.dragging]:after:bg-accent " +
    "focus-visible:after:bg-accent focus-visible:outline-none max-[720px]:hidden",
  brandRow:
    "brand-row flex items-center gap-2 pt-4 pr-0 pb-2 pl-0 border-b-2 border-b-grass mt-0 mr-3 mb-0 " +
    "ml-3 [.app.collapsed_&]:hidden",
  brandMark: "brand-mark inline-flex shrink-0",
  brandName:
    "brand-name font-mono font-bold text-xl leading-[1.2] " +
    "[text-shadow:2px_2px_0_var(--tree-accent-soft-border)] tracking-[0.02em] flex-1 min-w-0",
  brandActions: "brand-actions flex gap-0.5 ml-auto shrink-0",
  inboxWrap:
    "inbox-wrap relative pt-0 pr-3 pb-1 pl-3 [.sidebar-dock_&]:pt-0 [.sidebar-dock_&]:pr-0 " +
    "[.sidebar-dock_&]:pb-0 [.sidebar-dock_&]:pl-0",
  inboxChip:
    "inbox-chip flex items-center gap-2 w-full pt-1.5 pr-2 pb-1.5 pl-2 bg-accent-soft text-accent " +
    "border border-accent-line rounded-md text-xs font-semibold leading-[1.4] cursor-pointer " +
    "transition-[filter] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "[&.is-failed]:bg-danger-bg [&.is-failed]:text-danger [&.is-failed]:border-danger " +
    "[&.is-waiting]:bg-waiting-bg [&.is-waiting]:text-waiting [&.is-waiting]:border-waiting " +
    "hover:brightness-[0.93] [&[aria-expanded='true']]:brightness-[0.93] " +
    "max-[720px]:[@media(hover:none)]:min-h-11",
  inboxGroupHead:
    "inbox-group-head [&.is-waiting]:text-waiting pt-1 pr-3 pb-1 pl-3 text-2xs font-bold " +
    "tracking-[0.04em] text-dim bg-base border-b border-b-line [&.is-failed]:text-danger",
  inboxChipDot: "inbox-chip-dot w-[6px] h-[6px] rounded-full bg-current shrink-0",
  inboxChipCount: "inbox-chip-count ml-auto tabular-nums",
  inboxPopover:
    "inbox-popover flex flex-col w-[var(--anchor-width)] min-w-[220px] outline-none " +
    "max-h-[min(420px,_60vh)] bg-panel border border-line rounded-lg shadow-lg overflow-hidden " +
    "animate-[popover-up-in_var(--tree-duration)_var(--tree-ease)]",
  inboxPopoverHead:
    "inbox-popover-head flex items-center justify-between pt-2 pr-3 pb-2 pl-3 border-b border-b-line " +
    "text-sm font-semibold text-ink",
  inboxPopoverCount: "inbox-popover-count text-2xs text-dim tabular-nums",
  inboxList: "inbox-list overflow-y-auto",
  inboxItem: "inbox-item flex items-stretch border-b border-b-line last:border-b-0",
  inboxItemMain:
    "inbox-item-main flex-1 min-w-0 flex flex-col gap-0.5 pt-2 pr-3 pb-2 pl-3 bg-transparent " +
    "border-none text-left cursor-pointer text-ink transition-[background-color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:bg-hover focus-visible:bg-hover",
  inboxItemTitle: "inbox-item-title text-sm whitespace-nowrap overflow-hidden text-ellipsis",
  inboxItemMeta: "inbox-item-meta flex items-center gap-1 min-w-0 text-2xs text-dim",
  inboxItemPath: "inbox-item-path flex-1 min-w-0 whitespace-nowrap overflow-hidden text-ellipsis",
  inboxItemTime: "inbox-item-time shrink-0 tabular-nums",
  inboxItemSeen:
    "inbox-item-seen shrink-0 w-[30px] bg-transparent border-none text-dim cursor-pointer " +
    "hover:bg-hover hover:text-accent focus-visible:bg-hover focus-visible:text-accent",
  inboxPopoverFoot: "inbox-popover-foot flex justify-end pt-1 pr-2 pb-1 pl-2 border-t border-t-line",
  brandSearch: "brand-search pt-0 pr-3 pb-1 pl-3 [.app.collapsed_&]:hidden",
  sidebarNew: "sidebar-new [.app.collapsed_&]:hidden flex flex-col gap-2 pt-3 pr-3 pb-1 pl-3",
  tree: "tree [.app.collapsed_&]:hidden flex-1 overflow-y-auto pt-1 pr-2 pb-2 pl-2 flex flex-col gap-0.5",
  sidebarDock:
    "sidebar-dock [.app.collapsed_&]:hidden shrink-0 max-h-[62%] overflow-y-auto border-t border-t-line " +
    "pt-2 pr-3 pb-2 pl-3 flex flex-col gap-2",
  sidebarRail:
    "sidebar-rail hidden [.app.collapsed_&]:flex [.app.collapsed_&]:flex-1 [.app.collapsed_&]:w-full " +
    "[.app.collapsed_&]:flex-col [.app.collapsed_&]:items-center [.app.collapsed_&]:gap-1 " +
    "[.app.collapsed_&]:pt-1 [.app.collapsed_&]:pr-1 [.app.collapsed_&]:pb-1 [.app.collapsed_&]:pl-1 " +
    "max-[720px]:[.app.collapsed_&]:hidden!",
  railAction: "rail-action shrink-0",
  railSuperSlot: "rail-super-slot mt-auto",
  railLogo: "rail-logo items-center justify-center",
  railRunningDot: "rail-running-dot block w-2 h-2 rounded-full bg-danger shrink-0 mt-1",
  railInboxCount:
    "rail-inbox-count absolute top-[-5px] right-[-7px] min-w-[14px] pt-0 pr-[3px] pb-0 pl-[3px] " +
    "border border-accent rounded-lg bg-panel text-accent text-[9px] leading-[12px] font-bold " +
    "text-center tabular-nums pointer-events-none [&.is-failed]:border-danger " +
    "[&.is-failed]:text-danger [&.is-waiting]:border-waiting [&.is-waiting]:text-waiting",
  searchScopeHint: "search-scope-hint text-2xs text-dim leading-[1.5] pt-1",
  newDialogBtn:
    "new-dialog-btn w-full shadow-sm border border-transparent rounded-md bg-accent text-panel " +
    "text-sm font-semibold leading-5 pt-2 pr-0 pb-2 pl-0 cursor-pointer flex items-center " +
    "justify-center gap-1.5 transition-[filter] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:brightness-[0.93] active:brightness-[0.88] focus-visible:outline-2 " +
    "focus-visible:outline-accent focus-visible:outline-offset-2",
  newBranchBtn:
    "new-branch-btn w-full bg-transparent border border-dashed border-line-strong rounded-md text-dim " +
    "text-xs leading-5 pt-1.5 pr-0 pb-1.5 pl-0 cursor-pointer transition-[color,border-color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:text-accent hover:border-accent",
  branchIcon: "branch-icon inline-flex w-4 h-4 items-center justify-center shrink-0",
  treeChildren: "tree-children ml-[9px] mt-0.5 border-l border-l-line pl-[6px] flex flex-col gap-0.5",
  treeRow:
    "tree-row relative flex min-h-7 items-center gap-1 border-l-2 border-l-transparent rounded-md pr-1 " +
    "bg-panel transition-[background-color,border-color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-hover [&.active]:border-l-accent [&.active]:bg-active! " +
    "[&.active]:shadow-[inset_0_-2px_0_var(--tree-px-grass)] [&.is-archived]:opacity-65 " +
    "[&.is-confirming]:bg-hover!",
  treeNode:
    "tree-node flex gap-1.5 items-center flex-1 min-w-0 text-left bg-transparent border-none rounded-md " +
    "pt-[3px] pr-2 pb-[3px] pl-1 cursor-pointer text-inherit transition-[padding-right] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] [.tree-row:hover_&]:pr-17 " +
    "[.tree-row:focus-within_&]:pr-17 [.tree-row.is-confirming_&]:pr-17 " +
    "max-[720px]:[@media(hover:none)]:pt-2 max-[720px]:[@media(hover:none)]:pr-1.5 " +
    "max-[720px]:[@media(hover:none)]:pb-2 max-[720px]:[@media(hover:none)]:pl-1.5",
  chev:
    "chev w-4 h-7 shrink-0 inline-flex items-center justify-center bg-transparent border-none " +
    "cursor-pointer text-dim text-sm leading-none pt-0 pr-0 pb-0 pl-0 transition-[transform] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] [&.open]:[transform:rotate(90deg)] " +
    "[&.x-hidden]:invisible max-[720px]:[@media(hover:none)]:w-10 " +
    "max-[720px]:[@media(hover:none)]:h-10",
  nodeActions:
    "node-actions absolute right-1 top-1/2 [transform:translateY(-50%)] flex gap-1 items-center pl-2 " +
    "[background-color:inherit] opacity-0 invisible pointer-events-none transition-[opacity] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] [.tree-row:hover_&]:opacity-100 " +
    "[.tree-row:hover_&]:visible [.tree-row:hover_&]:pointer-events-auto " +
    "[.tree-row:focus-within_&]:opacity-100 [.tree-row:focus-within_&]:visible " +
    "[.tree-row:focus-within_&]:pointer-events-auto [.tree-row.is-confirming_&]:opacity-100 " +
    "[.tree-row.is-confirming_&]:visible [.tree-row.is-confirming_&]:pointer-events-auto " +
    "[@media(hover:none)]:static [@media(hover:none)]:transform-none [@media(hover:none)]:pl-0 " +
    "[@media(hover:none)]:bg-transparent [@media(hover:none)]:opacity-100 " +
    "[@media(hover:none)]:visible [@media(hover:none)]:pointer-events-auto",
  deletePopover:
    "delete-popover absolute right-2 w-[240px] max-w-[calc(100%_-_var(--tree-space-3))] z-30 flex " +
    "flex-col gap-2 bg-panel border border-line rounded-lg shadow-lg pt-2 pr-3 pb-2 pl-3 " +
    "animate-[popover-down-in_var(--tree-duration)_var(--tree-ease)]",
  deletePopoverTitle: "delete-popover-title text-sm font-semibold text-ink [overflow-wrap:anywhere]",
  deletePopoverDesc: "delete-popover-desc text-xs leading-[1.5] text-warn-text",
  deletePopoverActions: "delete-popover-actions flex justify-end gap-2",
  nodeTitle: "node-title flex-1 min-w-0 text-sm leading-5 whitespace-nowrap overflow-hidden text-ellipsis",
  childCount: "child-count inline-flex h-5 min-w-[2.5em] shrink-0 items-center justify-end text-2xs leading-none text-dim whitespace-nowrap tabular-nums",
  childRunning: "child-running text-accent",
  statusDotWrap: "status-dot-wrap relative inline-flex h-5 items-center shrink-0 z-1",
  inflightDot:
    "inflight-dot absolute top-[-1px] right-[-2px] w-[7px] h-[7px] rounded-full bg-warn " +
    "animate-[block-pulse_1.2s_ease-in-out_infinite] [.status-dot-wrap:has(.unread-dot)_&]:top-auto " +
    "[.status-dot-wrap:has(.unread-dot)_&]:bottom-[-1px]",
  unreadDot:
    "unread-dot absolute top-[-1px] right-[-2px] w-[7px] h-[7px] rounded-full bg-accent " +
    "shadow-[0_0_0_1px_var(--tree-bg-panel)] transition-[box-shadow] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] [.tree-row:hover_&]:shadow-[0_0_0_1px_var(--tree-bg-hover)] " +
    "[.tree-row.active_&]:shadow-[0_0_0_1px_var(--tree-bg-active)] [&.is-failed]:bg-danger",
  threadIcon: "thread-icon inline-flex",
  superTree: "super-tree inline-flex items-end shrink-0",
  superText: "super-text flex-1 min-w-0 flex flex-col gap-[1px]",
  superName: "super-name text-lg font-bold leading-[1.35] whitespace-nowrap overflow-hidden text-ellipsis",
  superSub: "super-sub text-xs leading-[1.4] text-dim whitespace-nowrap overflow-hidden text-ellipsis",
  superDot:
    "super-dot w-2 h-2 rounded-full shrink-0 bg-accent [&.is-waiting]:bg-waiting " +
    "[&.is-failed]:bg-danger [&.is-unread]:bg-accent [&.is-running]:bg-moss " +
    "[&.is-running]:animate-[block-pulse_1.2s_ease-in-out_infinite]",
  railSuper:
    "rail-super [&.active]:bg-active! [&.active]:shadow-[inset_0_-2px_0_var(--tree-px-grass)] " +
    "[&.rail-super]:w-9! [&.rail-super]:h-9! [&.rail-super_svg]:w-8 [&.rail-super_svg]:h-8",
  superDotRail:
    "super-dot-rail absolute top-[1px] right-[1px] shadow-[0_0_0_1px_var(--tree-bg-panel)] " +
    "pointer-events-none",
  // Branches 区汇总行（可整体折叠）：状态计数折叠时仍可见，Branch 全折叠也知道谁在跑。
  branchesHead:
    "branches-head flex min-h-7 w-full items-center gap-1 rounded-md border-0 bg-transparent pr-1 " +
    "font-[inherit] text-sm font-semibold text-ink cursor-pointer hover:bg-hover " +
    "focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2",
  branchesHeadTitle: "branches-head-title flex-1 min-w-0 text-left whitespace-nowrap overflow-hidden text-ellipsis",
  // 状态计数（绿=运行中 Thread 数、黄=等你决策数）：点+数字，Branch 行与汇总行共用。
  statusCounts: "status-counts inline-flex shrink-0 items-center gap-2 tabular-nums",
  statusCount: "status-count inline-flex items-center gap-1 text-2xs leading-none",
  statusCountDot: "status-count-dot w-[7px] h-[7px] rounded-full shrink-0",
  // Super Tree dash card（底部大卡）：头（点进总管）+ 三格大数字 + 运行/等你列表 + 今日汇总。
  dashCard:
    "dash-card flex flex-col gap-2 rounded-lg border border-accent-line border-t-2 border-t-grass " +
    "bg-accent-soft pt-2.5 pr-3 pb-2.5 pl-3 [&.active]:border-accent",
  dashHead:
    "dash-head flex w-full items-center gap-2.5 border-0 bg-transparent p-0 font-[inherit] " +
    "text-inherit text-left cursor-pointer rounded-md focus-visible:outline-2 " +
    "focus-visible:outline-accent focus-visible:outline-offset-2",
  dashStats: "dash-stats grid grid-cols-3 gap-2",
  dashStat:
    "dash-stat flex flex-col items-center gap-0.5 rounded-md bg-panel/70 pt-1.5 pr-1 pb-1.5 pl-1 " +
    "border-0 font-[inherit] text-inherit",
  dashStatBtn: "dash-stat-btn cursor-pointer hover:bg-panel focus-visible:outline-2 focus-visible:outline-accent",
  dashStatNum: "dash-stat-num text-xl font-bold leading-none tabular-nums",
  dashStatLabel: "dash-stat-label text-2xs leading-none text-dim whitespace-nowrap",
  dashSection: "dash-section flex flex-col gap-0.5",
  dashSectionTitle: "dash-section-title text-2xs leading-5 text-dim",
  dashRow:
    "dash-row flex w-full min-h-6 items-center gap-1.5 rounded-md border-0 bg-transparent pr-1 pl-1 " +
    "font-[inherit] text-[13px] leading-5 text-ink text-left cursor-pointer hover:bg-panel/70 " +
    "focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2",
  dashRowTitle: "dash-row-title flex-1 min-w-0 whitespace-nowrap overflow-hidden text-ellipsis",
  dashRowMeta: "dash-row-meta shrink-0 text-2xs leading-none text-dim tabular-nums whitespace-nowrap",
  dashKids:
    "dash-kids shrink-0 rounded-full bg-panel/80 pt-0.5 pr-1.5 pb-0.5 pl-1.5 text-2xs leading-none " +
    "text-dim tabular-nums whitespace-nowrap",
  dashMore: "dash-more pl-1 text-2xs leading-5 text-dim",
  dashToday: "dash-today border-t border-t-accent-line pt-1.5 text-xs leading-5 text-dim tabular-nums",
  main: "main col-start-2 row-start-1 flex flex-col min-w-0 min-h-0 max-[720px]:col-start-1",
  threadSwitch: "thread-switch flex flex-col flex-1 min-h-0 animate-[thread-enter_180ms_ease-out]",
  mainTabs:
    "main-tabs flex items-stretch gap-0.5 pt-0 pr-6 pb-0 pl-6 border-b border-b-line bg-panel " +
    "shrink-0 min-h-[var(--tree-tabbar-h)] max-[720px]:pt-0 max-[720px]:pr-2 max-[720px]:pb-0 " +
    "max-[720px]:pl-2 max-[720px]:overflow-x-auto",
  mainTab:
    "main-tab inline-flex items-center gap-1.5 bg-transparent border-0 border-b-2 " +
    "border-b-transparent rounded-[var(--tree-radius-md)_var(--tree-radius-md)_0_0] pt-2 pr-3 pb-2 " +
    "pl-3 text-sm text-dim cursor-pointer transition-[background-color,color,border-color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:text-ink hover:bg-hover " +
    "[&.is-active]:text-ink! [&.is-active]:border-b-accent! max-[720px]:shrink-0 " +
    "max-[720px]:whitespace-nowrap max-[720px]:min-h-11",
  mainTabStat: "main-tab-stat inline-flex gap-1 font-mono text-2xs tabular-nums",
  mainTabUntracked: "main-tab-untracked text-dim",
  mainTabWrap: "main-tab-wrap inline-flex items-stretch max-[720px]:shrink-0",
  mainTabClose:
    "main-tab-close self-center bg-transparent border-none pt-0 pr-[5px] pb-0 pl-[5px] text-dim " +
    "text-lg leading-none cursor-pointer transition-[color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:text-ink max-[720px]:inline-flex max-[720px]:items-center " +
    "max-[720px]:justify-center max-[720px]:min-w-11 max-[720px]:min-h-11",
  mainTabsActions: "main-tabs-actions ml-auto inline-flex items-center gap-0.5 shrink-0",
  mainTabPanelToggle:
    "main-tab-panel-toggle self-center w-7 h-7 inline-flex items-center justify-center bg-transparent " +
    "border-none pt-0 pr-0 pb-0 pl-0 text-dim cursor-pointer shrink-0 leading-none [&_svg]:block " +
    "enabled:hover:text-ink [&.is-active]:text-accent disabled:opacity-45 disabled:cursor-default " +
    "max-[1499px]:hidden",
  mainTabFullscreenToggle:
    "main-tab-fullscreen-toggle self-center w-7 h-7 inline-flex items-center justify-center " +
    "bg-transparent border-none pt-0 pr-0 pb-0 pl-0 text-dim cursor-pointer shrink-0 leading-none " +
    "[&_svg]:block enabled:hover:text-ink [&.is-active]:text-accent disabled:opacity-45 " +
    "disabled:cursor-default max-[720px]:shrink-0 max-[720px]:min-w-11 max-[720px]:min-h-11",
  terminalArea: "terminal-area flex-1 min-h-0 flex bg-term [&.x-hidden]:hidden",
  terminalPane: "terminal-pane flex flex-1 flex-col min-h-0 pt-2 pr-3 pb-2 pl-3 bg-term",
  terminalHost: "terminal-host flex-1 min-h-0 [&_.xterm]:h-full",
  terminalFoot: "terminal-foot flex items-center gap-2 shrink-0 pt-2 text-term-dim text-xs",
  link:
    "link [.terminal-foot_&]:text-term-cmd bg-transparent border-none text-accent cursor-pointer " +
    "text-xs pt-0.5 pr-0 pb-0.5 pl-0",
  rightPanel:
    "right-panel col-start-3 row-start-1 flex flex-col min-w-0 min-h-0 overflow-hidden border-l " +
    "border-l-term-line bg-term relative animate-[panel-enter_180ms_ease-out] " +
    "[.app:not(.panel-open)_&]:pointer-events-none max-[1499px]:hidden",
  rightPanelResizer:
    "right-panel-resizer absolute top-0 bottom-0 -left-1 w-[9px] cursor-ew-resize touch-none z-5 " +
    "after:content-[''] after:absolute after:top-0 after:bottom-0 after:right-[3px] after:w-[3px] " +
    "after:bg-transparent after:transition-[background-color] after:duration-[var(--tree-duration)] " +
    "after:ease-[var(--tree-ease)] hover:after:bg-accent [&.dragging]:after:bg-accent " +
    "focus-visible:after:bg-accent focus-visible:outline-none",
  rightPanelPaneSeparator:
    "right-panel-pane-separator focus-visible:outline-none relative h-[9px] shrink-0 cursor-ns-resize " +
    "touch-none z-4 after:content-[''] after:absolute after:left-0 after:right-0 after:top-1 " +
    "after:h-[1px] after:bg-term-line hover:after:bg-accent [&.dragging]:after:bg-accent " +
    "focus-visible:after:bg-accent",
  rightPanelHead:
    "right-panel-head flex items-center gap-2 h-[var(--tree-tabbar-h)] pt-0 pr-3 pb-0 pl-3 border-b " +
    "border-b-term-line shrink-0",
  rightPanelTitle: "right-panel-title flex-1 text-sm font-semibold text-term-fg",
  rightPanelClose:
    "right-panel-close w-7 h-7 bg-transparent border-none pt-0 pr-0 pb-0 pl-0 text-term-dim text-lg " +
    "leading-none cursor-pointer inline-flex items-center justify-center shrink-0 hover:text-term-fg",
  rightPanelBody: "right-panel-body flex-1 flex min-h-0",
  rightPanelSplit:
    "right-panel-split w-7 h-7 bg-transparent border-none pt-0 pr-0 pb-0 pl-0 text-term-dim " +
    "cursor-pointer leading-none inline-flex items-center justify-center shrink-0 " +
    "enabled:hover:text-term-fg disabled:opacity-45 disabled:cursor-default [&_svg]:block",
  rightPanelPanes: "right-panel-panes flex-1 flex flex-col min-h-0 min-w-0",
  rightPanelPane: "right-panel-pane flex flex-col min-h-0 min-w-0 basis-[0%]",
  termMenuBackdrop: "term-menu-backdrop fixed inset-0 z-60",
  termContextMenu:
    "term-context-menu fixed z-61 flex flex-col min-w-47 pt-1 pr-1 pb-1 pl-1 bg-panel border " +
    "border-line rounded-lg shadow-lg animate-[popover-down-in_var(--tree-duration)_var(--tree-ease)] " +
    "[&_button]:pt-2 [&_button]:pr-3 [&_button]:pb-2 [&_button]:pl-3 [&_button]:text-left " +
    "[&_button]:bg-transparent [&_button]:border-none [&_button]:rounded-sm [&_button]:text-ink " +
    "[&_button]:text-sm [&_button]:cursor-pointer [&_button]:transition-[background-color] " +
    "[&_button]:duration-[var(--tree-duration)] [&_button]:ease-[var(--tree-ease)] " +
    "[&_button:hover:not(:disabled)]:bg-accent-soft [&_button:disabled]:text-dim " +
    "[&_button:disabled]:cursor-default [&_button:disabled]:opacity-45",
  termContextMenuHint: "term-context-menu-hint pt-2 pr-3 pb-2 pl-3 text-dim text-xs",
  brandEmpty:
    "brand-empty flex flex-col items-center justify-center gap-2 pt-4 pr-3 pb-4 pl-3 text-center " +
    "text-ink text-md [&_p]:mt-0 [&_p]:mr-0 [&_p]:mb-0 [&_p]:ml-0",
  brandEmptyTree: "brand-empty-tree inline-flex items-end",
  brandEmptyDetail: "brand-empty-detail mt-0 mr-0 mb-0 ml-0 text-ink-2 text-xs",
  msgActions:
    "msg-actions absolute top-[-14px] right-0 z-2 flex items-center gap-1 opacity-0 " +
    "pointer-events-none transition-[opacity] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "[.user-text-wrap:hover>&]:opacity-100 [.user-text-wrap:hover>&]:pointer-events-auto " +
    "[.user-text-wrap:focus-within>&]:opacity-100 " +
    "[.user-text-wrap:focus-within>&]:pointer-events-auto [.md-body-wrap:hover>&]:opacity-100 " +
    "[.md-body-wrap:hover>&]:pointer-events-auto [.md-body-wrap:focus-within>&]:opacity-100 " +
    "[.md-body-wrap:focus-within>&]:pointer-events-auto [@media(hover:none)]:static " +
    "[@media(hover:none)]:opacity-100 [@media(hover:none)]:pointer-events-auto " +
    "[@media(hover:none)]:justify-end [@media(hover:none)]:flex-wrap",
  msgActionBtn:
    "msg-action-btn inline-flex items-center justify-center border border-line rounded-sm bg-panel " +
    "text-ink-2 text-2xs leading-[1.2] pt-[1px] pr-1.5 pb-[1px] pl-1.5 cursor-pointer " +
    "whitespace-nowrap hover:text-ink hover:border-accent [&.is-ok]:text-ok! [&.is-ok]:border-ok! " +
    "[&.is-danger]:text-danger! [&.is-danger]:border-danger! [@media(hover:none)]:min-h-10",
  statusbar:
    "statusbar col-span-full row-start-2 flex gap-2 items-center pt-0 pr-3 pb-0 pl-3 bg-panel " +
    "border-t border-t-line text-xs h-9 min-w-0 [&_select]:text-xs [&_select]:text-ink " +
    "[&_select]:bg-panel [&_select]:border [&_select]:border-line [&_select]:rounded-sm " +
    "[&_select]:pt-[3px] [&_select]:pr-2 [&_select]:pb-[3px] [&_select]:pl-2 [&_select]:max-w-[220px] " +
    "[&_input]:text-xs [&_input]:text-ink [&_input]:bg-panel [&_input]:border [&_input]:border-line " +
    "[&_input]:rounded-sm [&_input]:pt-[3px] [&_input]:pr-2 [&_input]:pb-[3px] [&_input]:pl-2 " +
    "[&_input]:max-w-[220px] [&_select:disabled]:opacity-45 [&_select:disabled]:pointer-events-none " +
    "max-[720px]:[&_select]:text-[16px] max-[720px]:[&_input]:text-[16px] max-[720px]:h-auto " +
    "max-[720px]:min-h-11 max-[720px]:pt-1 max-[720px]:pb-1",
  statusLeft: "status-left flex gap-3 items-center self-stretch min-w-0 flex-1",
  statusRight: "status-right flex gap-2 items-center ml-auto shrink-0 max-[720px]:hidden",
  statusItem:
    "status-item flex gap-2 items-center min-w-0 [&.dim]:text-dim [&.dim]:whitespace-nowrap " +
    "max-[720px]:[.statusbar_.status-item_&.dim]:hidden",
  btwEntry: "btw-entry relative [&.is-open]:text-accent",
  btwEntryDot:
    "btw-entry-dot absolute top-[3px] right-[3px] w-[6px] h-[6px] rounded-full bg-accent " +
    "animate-[block-pulse_1.2s_ease-in-out_infinite]",
  statusBackend: "status-backend block flex-none w-[8em] overflow-hidden text-ellipsis",
  statusDot: "status-dot inline-flex items-center justify-center w-4 h-4 shrink-0",
  statusThinkingSelect: "status-thinking-select w-auto",
  usageStats: "usage-stats inline-flex gap-2 items-center max-[720px]:[.status-left>&]:hidden",
  statusPathWrap: "status-path-wrap inline-flex gap-1 items-center min-w-0 max-[720px]:hidden",
  statusPath:
    "status-path font-mono text-[length:inherit] [font-weight:inherit] max-w-[300px] overflow-hidden " +
    "text-ellipsis whitespace-nowrap bg-transparent border-none pt-0 pr-0 pb-0 pl-0 cursor-copy " +
    "text-left hover:text-ink",
  statusPathCopied: "status-path-copied text-2xs whitespace-nowrap shrink-0 [&.ok]:text-ok [&.err]:text-danger",
  statusDiv: "status-div text-faint select-none shrink-0",
  usageItem: "usage-item inline-flex gap-[3px] items-center [&_svg]:block [&_svg]:shrink-0",
  usageHit: "usage-hit text-2xs font-semibold tracking-[0.02em]",
  statusIconBtn:
    "status-icon-btn shrink-0 w-7 h-7 inline-flex items-center justify-center pt-0 pr-0 pb-0 pl-0 " +
    "[&.status-icon-btn]:w-7 [&.status-icon-btn]:h-7 [&.status-icon-btn]:pt-0 " +
    "[&.status-icon-btn]:pr-0 [&.status-icon-btn]:pb-0 [&.status-icon-btn]:pl-0 [&_svg]:w-4 " +
    "[&_svg]:h-4 [&_svg]:block max-[720px]:[@media(hover:none)]:w-10 " +
    "max-[720px]:[@media(hover:none)]:h-10 max-[720px]:[@media(hover:none)]:[&.status-icon-btn]:w-10! " +
    "max-[720px]:[@media(hover:none)]:[&.status-icon-btn]:h-10!",
  statusGearWrap: "status-gear-wrap relative inline-flex",
  statusUpdateDot:
    "status-update-dot absolute top-[2px] right-[2px] w-2 h-2 rounded-full bg-danger " +
    "pointer-events-none",
  statusUpdatePct:
    "status-update-pct absolute -top-1 right-[-10px] pt-0 pr-1 pb-0 pl-1 rounded-full bg-accent " +
    "text-panel text-2xs leading-[1.5] pointer-events-none",
  ctxTreeWrap: "ctx-tree-wrap relative inline-flex items-center h-full",
  ctxTreeBtn:
    "ctx-tree-btn w-auto min-w-7 gap-1.5 pt-0 pr-1.5 pb-0 pl-1.5 rounded-sm [&.ctx-tree-btn]:w-auto! " +
    "[&.ctx-tree-btn]:pt-0! [&.ctx-tree-btn]:pr-1.5! [&.ctx-tree-btn]:pb-0! [&.ctx-tree-btn]:pl-1.5! " +
    "[&.ctx-tree-btn]:rounded-sm! focus-visible:outline-2 focus-visible:outline-accent " +
    "focus-visible:-outline-offset-2 max-[720px]:[@media(hover:none)]:min-h-10",
  ctxTree: "ctx-tree inline-flex",
  ctxTreeSvg:
    "ctx-tree-svg [.ctx-tree-btn_&]:block [.ctx-tree-btn_&]:w-[18px] [.ctx-tree-btn_&]:h-[18px] " +
    "[.ctx-tree-btn_&]:shrink-0 [.ctx-tree.unknown_&]:opacity-45",
  ctxTreeBase: "ctx-tree-base fill-leaf opacity-8 [.ctx-tree.warn_&]:fill-warn [.ctx-tree.danger_&]:fill-danger",
  ctxTreeBody: "ctx-tree-body fill-leaf [.ctx-tree.warn_&]:fill-warn [.ctx-tree.danger_&]:fill-danger",
  ctxTreeHi:
    "ctx-tree-hi fill-[var(--tree-px-leaf-hi)] [.ctx-tree.warn_&]:fill-warn " +
    "[.ctx-tree.danger_&]:fill-danger",
  ctxTreeLo:
    "ctx-tree-lo fill-[var(--tree-px-leaf-lo)] [.ctx-tree.warn_&]:fill-warn " +
    "[.ctx-tree.danger_&]:fill-danger",
  ctxTreeTrunk: "ctx-tree-trunk fill-[var(--tree-px-wood)]",
  ctxTreeTrunkHi: "ctx-tree-trunk-hi fill-[var(--tree-px-wood-hi)]",
  ctxTreeTrunkLo: "ctx-tree-trunk-lo fill-[var(--tree-px-wood-lo)]",
  ctxTreeGround: "ctx-tree-ground fill-grass",
  ctxTreeOutline:
    "ctx-tree-outline fill-none stroke-[var(--tree-px-leaf-lo)] [stroke-width:1.3] " +
    "[.ctx-tree.warn_&]:stroke-warn [.ctx-tree.danger_&]:stroke-danger",
  ctxTreeTrunkOutline: "ctx-tree-trunk-outline fill-none stroke-[var(--tree-px-wood-lo)] [stroke-width:1.3]",
  ctxTreePct:
    "ctx-tree-pct font-mono text-2xs leading-none tracking-[0.02em] tabular-nums text-dim " +
    "[&.unknown]:text-faint",
  ctxPanel:
    "ctx-panel absolute bottom-9 left-0 z-20 w-[320px] max-w-[320px] max-h-[60dvh] overflow-auto pt-3 " +
    "pr-3 pb-3 pl-3 bg-panel border border-line rounded-lg shadow-lg text-xs " +
    "animate-[popover-up-in_var(--tree-duration)_var(--tree-ease)] " +
    "max-[720px]:[.ctx-tree-wrap_&]:left-auto max-[720px]:[.ctx-tree-wrap_&]:right-0 " +
    "max-[720px]:[.ctx-tree-wrap_&]:bottom-[calc(44px_+_var(--tree-space-2))] " +
    "max-[720px]:[.ctx-tree-wrap_&]:w-[min(320px,_calc(100vw_-_24px))] " +
    "max-[720px]:[.ctx-tree-wrap_&]:max-w-[calc(100vw_-_24px)]",
  ctxPanelTop: "ctx-panel-top flex flex-col gap-0.5",
  ctxPanelBottom: "ctx-panel-bottom flex flex-col gap-1 mt-2 pt-2 border-t border-t-line",
  ctxPanelLine:
    "ctx-panel-line text-dim leading-[1.5] whitespace-nowrap overflow-hidden text-ellipsis " +
    "[&.warn]:text-warn-text",
  ctxWindowLabel: "ctx-window-label text-dim leading-[1.5]",
  ctxBar: "ctx-bar relative h-[6px] rounded-full bg-hover mt-1",
  ctxBarZone: "ctx-bar-zone absolute top-0 bottom-0 left-0 rounded-full bg-accent-line",
  ctxBarUsed: "ctx-bar-used absolute top-0 bottom-0 left-0 rounded-full bg-accent [&.over]:bg-warn",
  ctxBarTick: "ctx-bar-tick absolute top-[-2px] bottom-[-2px] w-[3px] ml-[-1.5px] rounded-full bg-ink",
  ctxWindowLabels: "ctx-window-labels flex justify-between gap-3 text-dim leading-[1.5] tabular-nums",
  ctxWindowUsed: "ctx-window-used text-ink font-semibold",
  inflightWrap: "inflight-wrap relative inline-flex items-center h-full shrink-0",
  inflightBadge:
    "inflight-badge inline-flex items-center bg-accent-soft border border-accent-line rounded-sm " +
    "text-accent font-mono text-2xs leading-[1.4] pt-0.5 pr-2 pb-0.5 pl-2 whitespace-nowrap " +
    "cursor-pointer tabular-nums hover:bg-accent-press focus-visible:outline-2 " +
    "focus-visible:outline-accent focus-visible:-outline-offset-2",
  inflightPanel:
    "inflight-panel absolute bottom-9 left-0 z-20 w-[360px] max-w-[calc(100vw_-_var(--tree-space-5))] " +
    "max-h-[60dvh] overflow-auto pt-3 pr-3 pb-3 pl-3 bg-panel border border-line rounded-lg shadow-lg " +
    "text-xs animate-[popover-up-in_var(--tree-duration)_var(--tree-ease)] " +
    "max-[720px]:[.inflight-wrap_&]:left-auto max-[720px]:[.inflight-wrap_&]:right-0 " +
    "max-[720px]:[.inflight-wrap_&]:bottom-[calc(44px_+_var(--tree-space-2))] " +
    "max-[720px]:[.inflight-wrap_&]:w-[min(320px,_calc(100vw_-_24px))] " +
    "max-[720px]:[.inflight-wrap_&]:max-w-[calc(100vw_-_24px)]",
  inflightSection:
    "inflight-section [.inflight-section+&]:mt-2 [.inflight-section+&]:pt-2 " +
    "[.inflight-section+&]:border-t [.inflight-section+&]:border-t-line",
  inflightTitle: "inflight-title text-ink font-semibold leading-[1.5]",
  inflightNote: "inflight-note text-dim text-2xs leading-[1.5]",
  inflightEmpty: "inflight-empty text-faint text-2xs leading-[1.5]",
  inflightList: "inflight-list list-none mt-1 mr-0 mb-0 ml-0 pt-0 pr-0 pb-0 pl-0 flex flex-col gap-1",
  inflightRow:
    "inflight-row flex items-baseline gap-2 min-w-0 leading-[1.5] [&.is-job]:flex-col " +
    "[&.is-job]:items-stretch [&.is-job]:gap-0.5 [&.is-job]:pt-1 [&.is-job]:pr-2 [&.is-job]:pb-1 " +
    "[&.is-job]:pl-2 [&.is-job]:border [&.is-job]:border-line [&.is-job]:rounded-sm " +
    "[&.is-job.is-running]:border-accent-line [&.is-job.is-running]:bg-accent-soft",
  inflightSrc: "inflight-src shrink-0 text-accent font-mono text-2xs [&.is-exec]:text-warn-text",
  inflightLabel: "inflight-label text-ink min-w-0 overflow-hidden text-ellipsis whitespace-nowrap",
  inflightJobTop: "inflight-job-top flex items-center gap-1 min-w-0 [&_svg]:shrink-0 [&_svg]:text-dim",
  inflightCmd: "inflight-cmd font-mono text-ink min-w-0 overflow-hidden text-ellipsis whitespace-nowrap",
  inflightJobMeta:
    "inflight-job-meta text-dim text-2xs leading-[1.5] pl-[calc(12px_+_var(--tree-space-1))] " +
    "[overflow-wrap:anywhere]",
  msgNav:
    "msg-nav fixed right-[10px] top-1/2 -translate-y-1/2 z-20 w-7 max-h-[60vh] overflow-y-auto flex " +
    "flex-col gap-1.5 pt-2 pr-0 pb-2 pl-0 bg-transparent border-0 shadow-none " +
    "[transition:width_0.18s_ease,_background_0.18s_ease,_padding_0.18s_ease,_border-color_0.18s_ease] " +
    "hover:w-auto hover:min-w-[220px] hover:max-w-[280px] hover:bg-panel hover:border " +
    "hover:border-line hover:rounded-xl hover:pt-2.5 hover:pr-2 hover:pb-2.5 hover:pl-2 hover:gap-0.5 " +
    "hover:shadow-lg [&:focus-within]:w-auto [&:focus-within]:min-w-[220px] " +
    "[&:focus-within]:max-w-[280px] [&:focus-within]:bg-panel [&:focus-within]:border " +
    "[&:focus-within]:border-line [&:focus-within]:rounded-xl [&:focus-within]:pt-2.5 " +
    "[&:focus-within]:pr-2 [&:focus-within]:pb-2.5 [&:focus-within]:pl-2 [&:focus-within]:gap-0.5 " +
    "[&:focus-within]:shadow-lg max-[1100px]:hidden " +
    "min-[1500px]:[.app_&]:right-[calc(var(--panel-track,_0px)_+_10px)]",
  msgNavItem:
    "msg-nav-item flex items-center justify-end w-full bg-transparent border-none rounded-md pt-1 " +
    "pr-[7px] pb-1 pl-1 cursor-pointer [transition:background_0.15s_ease] focus-visible:outline-2 " +
    "focus-visible:outline-accent focus-visible:outline-offset-2 [.msg-nav:hover_&]:gap-2 " +
    "[.msg-nav:hover_&]:pt-1.5 [.msg-nav:hover_&]:pr-2.5 [.msg-nav:hover_&]:pb-1.5 " +
    "[.msg-nav:hover_&]:pl-3 [.msg-nav:hover_&]:rounded-lg [.msg-nav:focus-within_&]:gap-2 " +
    "[.msg-nav:focus-within_&]:pt-1.5 [.msg-nav:focus-within_&]:pr-2.5 " +
    "[.msg-nav:focus-within_&]:pb-1.5 [.msg-nav:focus-within_&]:pl-3 " +
    "[.msg-nav:focus-within_&]:rounded-lg [.msg-nav:hover_&:hover]:bg-hover " +
    "[.msg-nav:focus-within_&:hover]:bg-hover",
  msgNavLabel:
    "msg-nav-label hidden [.msg-nav:hover_&]:block [.msg-nav:hover_&]:flex-1 " +
    "[.msg-nav:hover_&]:min-w-0 [.msg-nav:hover_&]:text-right [.msg-nav:hover_&]:text-sm " +
    "[.msg-nav:hover_&]:leading-[1.6] [.msg-nav:hover_&]:text-ink " +
    "[.msg-nav:hover_&]:whitespace-nowrap [.msg-nav:hover_&]:overflow-hidden " +
    "[.msg-nav:hover_&]:text-ellipsis [.msg-nav:focus-within_&]:block " +
    "[.msg-nav:focus-within_&]:flex-1 [.msg-nav:focus-within_&]:min-w-0 " +
    "[.msg-nav:focus-within_&]:text-right [.msg-nav:focus-within_&]:text-sm " +
    "[.msg-nav:focus-within_&]:leading-[1.6] [.msg-nav:focus-within_&]:text-ink " +
    "[.msg-nav:focus-within_&]:whitespace-nowrap [.msg-nav:focus-within_&]:overflow-hidden " +
    "[.msg-nav:focus-within_&]:text-ellipsis [.msg-nav:hover_.msg-nav-item.is-active_&]:text-accent " +
    "[.msg-nav:focus-within_.msg-nav-item.is-active_&]:text-accent",
  msgNavBar:
    "msg-nav-bar w-[14px] h-[3px] rounded-[2px] bg-dim ml-auto shrink-0 " +
    "transition-[width,background-color] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "[.msg-nav-item.is-active_&]:bg-accent [.msg-nav-item.is-active_&]:w-5 [.msg-nav:hover_&]:w-3 " +
    "[.msg-nav:hover_&]:ml-0 [.msg-nav:focus-within_&]:w-3 [.msg-nav:focus-within_&]:ml-0 " +
    "[.msg-nav:hover_.msg-nav-item.is-active_&]:bg-accent " +
    "[.msg-nav:hover_.msg-nav-item.is-active_&]:w-3 " +
    "[.msg-nav:focus-within_.msg-nav-item.is-active_&]:bg-accent " +
    "[.msg-nav:focus-within_.msg-nav-item.is-active_&]:w-3",
  buildStaleBanner:
    "build-stale-banner fixed top-0 left-0 right-0 z-45 flex items-center justify-center gap-3 pt-1.5 " +
    "pr-4 pb-1.5 pl-4 bg-panel border-b border-b-warn text-warn-text text-xs leading-[1.5] shadow-md",
  btwPanel:
    "btw-panel flex flex-col gap-3 w-[min(680px,_100%)]! max-h-[min(80vh,_760px)]! pt-4 pr-4 pb-4 " +
    "pl-4 bg-panel border border-line rounded-xl shadow-lg",
  btwHeader: "btw-header flex items-center gap-2",
  btwTitle: "btw-title text-md font-semibold tracking-[0.01em] text-ink",
  btwSub: "btw-sub flex-auto min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-2xs text-dim",
  btwBody: "btw-body flex-auto min-h-0 overflow-y-auto flex flex-col gap-3",
  btwTurn: "btw-turn flex flex-col gap-2",
  btwQuestion:
    "btw-question text-sm font-semibold leading-[1.6] text-ink-2 pl-2 border-l-3 border-l-accent " +
    "whitespace-pre-wrap break-words",
  btwAnswer: "btw-answer text-sm leading-[1.7] text-ink break-words min-w-0 [&.md-body]:text-sm",
  btwError: "btw-error text-xs leading-[1.5] text-danger whitespace-pre-wrap break-words",
  btwTurnMeta: "btw-turn-meta flex items-center gap-2",
  btwStatus:
    "btw-status text-2xs leading-[1.4] text-dim whitespace-nowrap [&.is-running]:text-accent " +
    "[&.is-running]:animate-[block-pulse_1.2s_ease-in-out_infinite] [&.is-complete]:text-ok " +
    "[&.is-error]:text-danger",
  btwEmpty: "btw-empty text-xs text-dim",
  btwRunning: "btw-running flex items-center gap-2 pt-1 pr-0 pb-1 pl-0",
  btwRunningTree: "btw-running-tree inline-flex items-end justify-center w-5 h-5 flex-none",
  btwRunningText:
    "btw-running-text flex-auto min-w-0 overflow-hidden text-ellipsis whitespace-nowrap font-mono " +
    "text-xs leading-[17px] text-faint",
  btwActions: "btw-actions flex items-center gap-2",
  btwCancelBtn: "btw-cancel-btn ml-auto",
  btwFollowup: "btw-followup flex items-stretch gap-2 [&>button]:self-end [&>button]:flex-none",
  btwInput:
    "btw-input flex-auto min-w-0 min-h-14 max-h-[30vh] resize-none pt-2 pr-2 pb-2 pl-2 bg-code-block " +
    "border border-line rounded-md text-ink font-[inherit] text-sm leading-[1.6] placeholder:text-dim " +
    "focus:outline-none focus:border-accent focus:shadow-[var(--tree-focus-ring)]",
  btwHistory: "btw-history flex flex-col gap-1 border-t border-t-line pt-3 max-h-40 overflow-y-auto",
  btwHistoryTitle: "btw-history-title text-xs font-semibold text-dim",
  btwHistoryItem:
    "btw-history-item flex items-center gap-2 w-full text-left pt-1 pr-2 pb-1 pl-2 min-h-7 " +
    "bg-transparent border border-transparent rounded-md cursor-pointer hover:bg-accent-soft " +
    "hover:border-accent [&.is-active]:bg-accent-soft! [&.is-active]:border-accent-line!",
  btwHistoryQuestion:
    "btw-history-question flex-auto min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-xs " +
    "text-ink",
  fbPanel:
    "fb-panel flex flex-col gap-2 w-[min(680px,_100%)]! max-h-[min(82vh,_760px)]! pt-4 pr-4 pb-4 pl-4 " +
    "bg-panel border border-line rounded-xl shadow-lg",
  fbHead: "fb-head flex items-center gap-2",
  fbTitle: "fb-title flex-auto text-sm font-semibold text-ink",
  fbIconBtn:
    "fb-icon-btn inline-flex items-center justify-center min-w-[26px] h-[26px] pt-0 pr-1 pb-0 pl-1 " +
    "bg-transparent border border-line rounded-sm text-ink text-sm cursor-pointer " +
    "enabled:hover:bg-accent-soft enabled:hover:border-accent disabled:opacity-45 " +
    "disabled:cursor-default",
  fbCrumbs: "fb-crumbs flex flex-wrap items-center gap-0.5 min-w-0 text-xs",
  fbCrumb: "fb-crumb inline-flex items-center gap-0.5 min-w-0",
  fbCrumbSep: "fb-crumb-sep text-faint",
  fbCrumbBtn:
    "fb-crumb-btn max-w-45 overflow-hidden text-ellipsis whitespace-nowrap pt-0.5 pr-1 pb-0.5 pl-1 " +
    "bg-transparent border-none rounded-sm text-accent font-[inherit] text-[length:inherit] " +
    "[font-weight:inherit] leading-[inherit] cursor-pointer enabled:hover:bg-accent-soft",
  fbToolbar: "fb-toolbar flex items-center gap-2",
  fbInput:
    "fb-input flex-auto min-w-0 pt-2 pr-2 pb-2 pl-2 bg-panel border border-line rounded-md text-ink " +
    "font-[inherit] text-sm placeholder:text-dim focus:outline-none focus:border-accent " +
    "focus:shadow-[var(--tree-focus-ring)]",
  fbToggle:
    "fb-toggle inline-flex items-center gap-1 flex-none text-xs text-dim cursor-pointer " +
    "whitespace-nowrap [&_input]:accent-accent",
  fbRecent: "fb-recent flex flex-col gap-1",
  fbSectionTitle: "fb-section-title text-2xs font-semibold text-dim",
  fbRecentList: "fb-recent-list flex flex-wrap gap-1",
  fbRecentItem:
    "fb-recent-item max-w-[200px] overflow-hidden text-ellipsis whitespace-nowrap pt-[3px] pr-2 " +
    "pb-[3px] pl-2 bg-base border border-line rounded-md text-ink text-xs cursor-pointer " +
    "enabled:hover:bg-accent-soft enabled:hover:border-accent",
  fbError: "fb-error pt-1 pr-2 pb-1 pl-2 bg-danger-bg rounded-sm",
  fbList:
    "fb-list flex-auto min-h-45 max-h-[340px] overflow-y-auto flex flex-col gap-0.5 border " +
    "border-line rounded-md pt-1 pr-1 pb-1 pl-1",
  fbRow:
    "fb-row flex items-center gap-2 w-full text-left pt-[5px] pr-2 pb-[5px] pl-2 bg-transparent " +
    "border border-transparent rounded-sm text-ink font-[inherit] text-xs [font-weight:inherit] " +
    "leading-[inherit] cursor-pointer enabled:hover:bg-accent-soft enabled:hover:border-accent-line " +
    "disabled:opacity-45 disabled:cursor-default",
  fbRowName: "fb-row-name flex-auto min-w-0 overflow-hidden text-ellipsis whitespace-nowrap",
  fbRowArrow: "fb-row-arrow flex-none text-dim",
  fbRowSpecial: "fb-row-special text-accent! font-semibold border-b border-b-line! rounded-sm mb-1",
  fbMore:
    "fb-more self-start pt-1 pr-3 pb-1 pl-3 bg-transparent border border-line rounded-md text-accent " +
    "font-[inherit] text-xs [font-weight:inherit] leading-[inherit] cursor-pointer " +
    "enabled:hover:bg-accent-soft",
  fbHint: "fb-hint pt-0.5 pr-2 pb-0.5 pl-2 text-2xs text-dim",
  fbFooter: "fb-footer flex flex-col gap-2 border-t border-t-line pt-3",
  fbCurrent: "fb-current font-mono text-2xs text-dim overflow-hidden text-ellipsis whitespace-nowrap",
  fbActions: "fb-actions flex flex-wrap items-center gap-2",
  mobileTopbar:
    "mobile-topbar hidden max-[720px]:flex max-[720px]:items-center max-[720px]:gap-2 " +
    "max-[720px]:shrink-0 max-[720px]:min-h-12 max-[720px]:pt-2 max-[720px]:pr-3 max-[720px]:pb-2 " +
    "max-[720px]:pl-3 max-[720px]:bg-panel max-[720px]:border-b max-[720px]:border-b-line",
  sidebarScrim:
    "sidebar-scrim hidden max-[720px]:block max-[720px]:fixed max-[720px]:inset-0 max-[720px]:z-40 " +
    "max-[720px]:pt-0 max-[720px]:pr-0 max-[720px]:pb-0 max-[720px]:pl-0 max-[720px]:border-none " +
    "max-[720px]:bg-mask max-[720px]:cursor-pointer",
  mobileNavBtn:
    "mobile-nav-btn max-[720px]:inline-flex max-[720px]:items-center max-[720px]:gap-1.5 " +
    "max-[720px]:shrink-0 max-[720px]:min-h-11 max-[720px]:pt-0 max-[720px]:pr-3 max-[720px]:pb-0 " +
    "max-[720px]:pl-3 max-[720px]:border max-[720px]:border-line max-[720px]:rounded-md " +
    "max-[720px]:bg-panel max-[720px]:text-ink max-[720px]:text-sm max-[720px]:cursor-pointer " +
    "max-[720px]:active:bg-hover",
  mobileTopbarTitle:
    "mobile-topbar-title max-[720px]:flex-1 max-[720px]:min-w-0 max-[720px]:text-sm " +
    "max-[720px]:font-semibold max-[720px]:whitespace-nowrap max-[720px]:overflow-hidden " +
    "max-[720px]:text-ellipsis",
  mobileInboxBtn:
    "mobile-inbox-btn max-[720px]:inline-flex max-[720px]:items-center max-[720px]:gap-1 " +
    "max-[720px]:shrink-0 max-[720px]:min-h-11 max-[720px]:pt-0 max-[720px]:pr-2 max-[720px]:pb-0 " +
    "max-[720px]:pl-2 max-[720px]:border max-[720px]:border-danger max-[720px]:rounded-md " +
    "max-[720px]:bg-danger-bg max-[720px]:text-danger max-[720px]:text-sm max-[720px]:font-semibold " +
    "max-[720px]:cursor-pointer max-[720px]:tabular-nums max-[720px]:active:brightness-[0.97]",
  mobileModelSelect:
    "mobile-model-select max-[720px]:shrink-0 max-[720px]:min-h-11 max-[720px]:max-w-[38vw] " +
    "max-[720px]:text-[16px] max-[720px]:text-ink max-[720px]:bg-panel max-[720px]:border " +
    "max-[720px]:border-line max-[720px]:rounded-md max-[720px]:pt-0 max-[720px]:pr-2 " +
    "max-[720px]:pb-0 max-[720px]:pl-2",
  waitingBadge:
    "waiting-badge inline-flex h-[18px] shrink-0 items-center pt-0 pr-1.5 pb-0 pl-1.5 rounded-full " +
    "bg-waiting-bg text-waiting border border-waiting text-2xs font-bold leading-none whitespace-nowrap",
  providerGuide:
    "provider-guide flex items-center gap-3 pt-2 pr-6 pb-2 pl-6 bg-accent-soft border-b " +
    "border-b-accent-line text-ink text-sm",
  providerGuideText: "provider-guide-text flex-1 min-w-0",
  brandHero: "brand-hero flex flex-col items-center gap-3 pt-6 pr-4 pb-6 pl-4 text-center",
  brandHeroSlogan: "brand-hero-slogan mt-0 mr-0 mb-0 ml-0 text-lg font-bold text-ink",
  brandHeroSub: "brand-hero-sub mt-0 mr-0 mb-0 ml-0 text-sm text-dim",
  brandHeroSteps:
    "brand-hero-steps flex flex-wrap justify-center gap-y-2 gap-x-4 mt-0 mr-0 mb-0 ml-0 pt-0 pr-0 " +
    "pb-3 pl-0 list-none text-sm text-ink-2 border-b-3 border-b-grass",
  brandHeroActions: "brand-hero-actions flex gap-2 flex-wrap justify-center",
  // 状态标记类：本身无样式，样式由基座常量的 [&.标记] / 祖先变体承载。
  dragging: "dragging",
  isFailed: "is-failed",
  isWaiting: "is-waiting",
  collapsed: "collapsed",
  panelOpen: "panel-open",
  active: "active",
  isArchived: "is-archived",
  open: "open",
  hidden: "x-hidden",
  isConfirming: "is-confirming",
  isUnread: "is-unread",
  isRunning: "is-running",
  isActive: "is-active",
  isOk: "is-ok",
  isDanger: "is-danger",
  dim: "dim",
  isOpen: "is-open",
  ok: "ok",
  err: "err",
  warn: "warn",
  danger: "danger",
  unknown: "unknown",
  over: "over",
  isExec: "is-exec",
  isJob: "is-job",
  isComplete: "is-complete",
  isError: "is-error",
} as const;
