// Git 域 Tailwind 工具类常量（原 git.module.css 迁移）：跨页共享件（gvBtn/gvRow 等）
// 用量大，收成常量串与 primitives 的 ui 同口径，调用点只换 import 来源。
// 取值全部经 styles/tailwind.css 的 @theme inline 映射到 --tree-* token，深浅自动跟随；
// text-xs/sm 自带默认行高比，与原 CSS「只设字号、行高继承 normal」不一致处显式 leading-[normal] 钉回。
// 组合态（danger/selected/active/badge/ref 等）一律给完整串，不靠工具类在生成样式表里的
// 先后序压过基座（同特异度时序不可靠）；窄屏/触屏媒体查询用 max-[...]/pointer-coarse 变体同值保留。

const trans = "transition duration-[var(--tree-duration)] ease-[var(--tree-ease)]";
const touchBtn = "max-[720px]:pointer-coarse:min-h-10 max-[720px]:pointer-coarse:min-w-10";

// ---- 底栏 git 一眼状态 / 推拉确认 ----
// gitStatus 与 shell 的 statusItem/dim（未迁 module，未进层）同挂：module 声明压过工具类，
// 原 git.module.css 靠双类特异度补偿 display/gap/hover 色；工具类无特异度可提，
// 这三项用 important 后缀等价复刻补偿（shell 迁完后仍同值，不依赖生成序）。
const gitStatus =
  `font-mono text-[length:inherit] leading-[normal] [font-weight:inherit] max-w-[360px] min-w-0 shrink overflow-hidden text-ellipsis whitespace-nowrap inline-flex! gap-[6px]! items-center border-none bg-transparent p-0 cursor-pointer ${trans} hover:text-ink! max-[720px]:max-w-[34vw]`;

const gvBtnBase =
  `shrink-0 px-2 py-[2px] border border-line rounded-sm bg-transparent text-xs leading-[1.5] whitespace-nowrap cursor-pointer ${trans} ${touchBtn} disabled:cursor-default disabled:opacity-45`;
const gvIconBtnBase =
  `shrink-0 size-7 inline-flex items-center justify-center p-0 border-none rounded-sm bg-transparent text-xs leading-none cursor-pointer ${trans} ${touchBtn} disabled:cursor-default disabled:opacity-45`;
const gvRowBase =
  `flex w-full items-center gap-2 px-3 py-1 border-none bg-transparent font-[inherit] text-xs leading-[normal] text-left text-ink cursor-pointer ${trans} hover:bg-hover max-[720px]:pointer-coarse:min-h-11`;
const gvPaneBase = "relative flex min-h-0 min-w-0 flex-col";
const gvBadgeBase = "shrink-0 px-1 py-0 border rounded-sm text-2xs leading-[1.5]";
const gvRefBase =
  "shrink-0 max-w-[120px] px-1 py-0 border rounded-sm text-2xs leading-[1.5] overflow-hidden text-ellipsis whitespace-nowrap";
const gvCardTitleBase =
  "shrink-0 max-w-[70%] overflow-hidden text-ellipsis whitespace-nowrap text-sm leading-[normal] font-semibold text-ink";
const gvCardEllipsisBase = "min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-dim";
const gvDiffBase = "min-h-0 flex-1 py-2 font-mono text-xs leading-[1.6]";
const gvDiffRowBase = "flex w-max min-w-full items-start gap-1 px-2";
const gvDiffTextBase = "whitespace-pre";

export const gitUi = {
  // 底栏
  gitStatus,
  gitBranch: "shrink-0 font-semibold",
  isDirty: "text-warn-text",
  gitHash: "shrink-0",
  gitItem: "inline-flex shrink-0 items-center gap-[2px]",
  gitAdd: "text-ok",
  gitDel: "text-danger",
  gitMod: "text-warn-text",
  gitUntracked: "text-dim",
  gitActions: "inline-flex shrink-0 items-center gap-[2px]",
  // 推拉钮 20px（底栏与 shell statusIconBtn 同挂时 28px 由 shell 双类补偿胜出，与原层序一致）；
  // svg 尺寸由 Icon size={12} 给，原 .git-action svg 定尺不再需要。
  gitAction:
    "size-5 min-h-5 min-w-5 max-[720px]:pointer-coarse:size-9 max-[720px]:pointer-coarse:min-h-9 max-[720px]:pointer-coarse:min-w-9",
  gitConfirm: "inline-flex min-w-0 shrink-0 items-center gap-1",
  // Git 视图状态栏内确认行可收缩（原 .gv-status .git-confirm 后代规则，改由调用方选串）。
  gitConfirmShrink: "inline-flex min-w-0 shrink items-center gap-1",
  gitConfirmText: "text-xs leading-[1.5] whitespace-nowrap text-warn-text",
  gitConfirmTextShrink:
    "min-w-0 overflow-hidden text-xs leading-[1.5] text-ellipsis whitespace-nowrap text-warn-text",
  gitConfirmBtn:
    `shrink-0 px-2 py-[2px] border border-danger rounded-sm bg-danger text-xs leading-[1.4] whitespace-nowrap text-panel cursor-pointer ${trans} hover:brightness-90`,
  gitConfirmCancel: "shrink-0 whitespace-nowrap",

  // Git 视图骨架
  gv: "flex min-h-0 min-w-0 flex-1 flex-col bg-base text-sm leading-[normal] text-ink",
  gvTabs:
    "flex min-h-[var(--tree-tabbar-h)] shrink-0 items-stretch gap-[2px] overflow-x-auto border-b border-line bg-panel px-4 py-0 max-[1100px]:px-2",
  gvTab:
    `inline-flex items-center px-3 py-2 border-x-0 border-t-0 border-b-2 border-solid border-b-transparent rounded-t-md bg-transparent text-sm leading-[normal] whitespace-nowrap text-dim cursor-pointer ${trans} hover:bg-hover hover:text-ink max-[720px]:pointer-coarse:min-h-11`,
  gvTabActive:
    `inline-flex items-center px-3 py-2 border-x-0 border-t-0 border-b-2 border-solid border-b-accent rounded-t-md bg-transparent text-sm leading-[normal] whitespace-nowrap text-ink cursor-pointer ${trans} hover:bg-hover hover:text-ink max-[720px]:pointer-coarse:min-h-11`,
  gvBody: "flex min-h-0 min-w-0 flex-1",
  gvSplit: "flex min-h-0 min-w-0 flex-1 max-[1100px]:flex-col",
  // 分栏子栏：原 .gv-split > .gv-pane-list/diff 的保底宽与窄屏单列规则直接并入串
  // （两栏只在 gvSplit 内出现）；compact 下 width 内联样式由调用方撤掉，w-auto 兜底。
  gvPaneList:
    `${gvPaneBase} min-w-[180px] shrink border-r border-line bg-panel max-[1100px]:w-auto max-[1100px]:min-w-0 max-[1100px]:flex-1 max-[1100px]:border-r-0`,
  gvPaneDiff:
    `${gvPaneBase} min-w-[220px] flex-1 bg-base max-[1100px]:w-auto max-[1100px]:min-w-0 max-[1100px]:flex-1`,
  gvPaneFull: `${gvPaneBase} flex-1 bg-panel`,
  gvResizer:
    "absolute top-0 right-[-5px] bottom-0 z-[5] w-[9px] cursor-ew-resize touch-none after:absolute after:top-0 after:bottom-0 after:left-1 after:w-px after:bg-transparent after:content-[''] hover:after:bg-accent focus-visible:after:bg-accent",

  // 底部状态栏
  gvStatus:
    "flex h-9 shrink-0 items-center gap-2 overflow-hidden border-t border-line bg-panel px-3 py-0 text-xs leading-[normal] text-dim max-[720px]:pointer-coarse:h-auto max-[720px]:pointer-coarse:min-h-11",
  gvStatusBranch:
    `min-w-0 max-w-[240px] shrink px-1 py-[2px] border-none rounded-sm bg-transparent font-[inherit] text-[length:inherit] leading-[normal] font-semibold text-ink cursor-pointer overflow-hidden text-ellipsis whitespace-nowrap ${trans} hover:bg-hover`,
  gvStatusHash: "shrink-0 font-mono",
  gvStatusClean: "shrink-0 text-ok",
  gvStatusCount: "shrink-0 font-mono",
  gvCountStaged: "text-accent",
  gvCountModified: "text-warn-text",
  gvCountUntracked: "text-dim",
  gvCountConflict: "text-danger",
  gvStatusActions: "ml-auto inline-flex shrink-0 items-center gap-[2px]",

  // 复用件
  gvIconBtn: `${gvIconBtnBase} text-dim hover:bg-hover hover:text-ink disabled:hover:bg-transparent disabled:hover:text-dim`,
  gvIconBtnActive: `${gvIconBtnBase} text-accent hover:bg-hover hover:text-ink disabled:hover:bg-transparent`,
  gvRowBtn:
    `shrink-0 size-[22px] inline-flex items-center justify-center p-0 border-none rounded-sm bg-transparent text-dim cursor-pointer ${trans} ${touchBtn} hover:bg-accent-soft hover:text-ink disabled:cursor-default disabled:opacity-45 disabled:hover:bg-transparent disabled:hover:text-dim`,
  gvBtn: `${gvBtnBase} text-ink hover:border-accent hover:bg-accent-soft disabled:hover:border-line disabled:hover:bg-transparent`,
  gvBtnDanger:
    `${gvBtnBase} text-dim hover:border-danger hover:bg-danger-bg hover:text-danger disabled:hover:border-line disabled:hover:bg-transparent disabled:hover:text-dim`,
  gvBtnDangerSolid:
    `${gvBtnBase} border-danger bg-danger text-panel hover:border-danger hover:bg-danger hover:text-panel hover:brightness-90 disabled:hover:brightness-100`,
  gvLinkbtn:
    `shrink-0 px-1 py-px border-none rounded-sm bg-transparent text-2xs leading-[normal] whitespace-nowrap text-dim cursor-pointer ${trans} hover:bg-hover hover:text-ink disabled:cursor-default disabled:opacity-45 disabled:hover:bg-transparent disabled:hover:text-dim`,

  // 工具条 / 提示 / 确认条
  gvToolbar:
    "flex min-h-[var(--tree-tabbar-h)] shrink-0 items-center gap-2 border-b border-line bg-panel px-3 py-1 text-xs leading-[normal] text-dim",
  gvToolbarTitle:
    "min-w-0 overflow-hidden text-sm leading-[normal] font-semibold text-ellipsis whitespace-nowrap text-ink",
  gvToolbarPath:
    "min-w-0 flex-1 overflow-hidden font-mono text-ellipsis whitespace-nowrap text-ink",
  gvToolbarTag:
    "shrink-0 px-1 py-0 border border-accent-line rounded-sm bg-accent-soft text-2xs leading-[normal] text-accent",
  gvToolbarSpacer: "min-w-0 flex-1",
  gvHint:
    "flex min-h-0 flex-1 items-center justify-center gap-2 p-4 text-center text-sm leading-[normal] text-dim",
  gvOpError:
    "shrink-0 border-b border-danger bg-danger-bg px-3 py-2 text-xs leading-[normal] break-words whitespace-pre-wrap text-danger",
  gvTruncated:
    "shrink-0 border-b border-line bg-panel px-3 py-1 text-2xs leading-[normal] text-warn-text",
  gvConfirm: "flex shrink-0 items-center gap-2 border-b border-danger bg-danger-bg px-3 py-2",
  gvConfirmText: "min-w-0 flex-1",
  gvConfirmTitle: "text-xs leading-[normal] font-semibold text-danger",
  gvConfirmDetail: "mt-[2px] text-2xs leading-[normal] break-all text-dim",
  gvConfirmActions: "inline-flex shrink-0 gap-1",

  // 输入控件
  gvInput:
    `min-w-0 flex-1 px-2 py-[3px] border border-line rounded-sm bg-base font-sans text-xs leading-[normal] text-ink ${trans} placeholder:text-faint focus:border-accent focus:shadow-[var(--tree-focus-ring)] focus:outline-none max-[720px]:text-[16px]`,
  gvFilter: "flex shrink-0 gap-2 border-b border-line px-3 py-2",
  gvForm: "flex shrink-0 flex-col gap-1 border-b border-line bg-panel px-3 py-2",
  gvFormRow: "flex items-center gap-2",
  gvFormLabel: "w-10 shrink-0 text-2xs leading-[normal] text-dim",
  gvFormActions: "flex justify-end gap-2",

  // 变更页
  gvCommit: "flex shrink-0 flex-col gap-2 border-b border-line bg-panel p-2",
  gvCommitInput:
    `min-h-[52px] max-h-[144px] w-full min-w-0 resize-y px-2 py-1 border border-line rounded-sm bg-base font-sans text-xs leading-[1.6] text-ink ${trans} focus:border-accent focus:shadow-[var(--tree-focus-ring)] max-[720px]:text-[16px]`,
  gvCommitActions: "flex min-w-0 items-center gap-2",
  gvCommitBtn: "shrink-0 whitespace-nowrap",
  gvCommitBlocker:
    "min-w-0 flex-1 overflow-hidden text-2xs leading-[1.4] text-ellipsis whitespace-nowrap text-dim",
  gvSelbar:
    "flex shrink-0 flex-wrap items-center gap-1 border-b border-line bg-panel px-3 py-1",
  gvSelbarCount: "mr-auto shrink-0 text-2xs leading-[normal] text-dim",
  gvList: "min-h-0 flex-1 overflow-y-auto",
  gvRow: gvRowBase,
  gvCheck:
    "m-0 size-[13px] shrink-0 cursor-pointer accent-accent disabled:cursor-default disabled:opacity-45 max-[720px]:pointer-coarse:size-5",
  gvChangeRow: gvRowBase,
  gvChangeRowSelected: `${gvRowBase} bg-active hover:bg-active`,
  gvChangeName: "flex min-w-0 flex-1 items-baseline gap-1 overflow-hidden",
  gvChangeBase:
    "max-w-[60%] shrink-0 overflow-hidden text-ellipsis whitespace-nowrap text-ink",
  gvStat: "inline-flex shrink-0 gap-1 font-mono text-2xs leading-[normal]",
  gvSection: "flex items-center gap-1 border-b border-line bg-panel px-2 py-[2px]",
  gvSectionToggle:
    `inline-flex min-w-0 flex-1 items-center gap-1 px-1 py-[2px] border-none rounded-sm bg-transparent text-xs leading-[normal] font-semibold text-left text-ink cursor-pointer ${trans} hover:bg-hover`,
  gvSectionLabel: "min-w-0 overflow-hidden text-ellipsis whitespace-nowrap",
  isStaged: "text-accent",
  gvTreeLead: "inline-flex w-[14px] shrink-0 items-center justify-center text-dim",
  gvCheckSlot: "inline-flex w-[13px] shrink-0 items-center justify-center",
  gvTreeIcon: "inline-flex w-[14px] shrink-0 items-center justify-center text-dim",
  gvTreeIndent: "shrink-0",
  gvTreeDirName: "min-w-0 flex-1 overflow-hidden font-medium text-ellipsis whitespace-nowrap",
  gvTreeDirNameCollapsed:
    "min-w-0 flex-1 overflow-hidden font-medium text-ellipsis whitespace-nowrap text-dim",
  gvTreeDirCount: "shrink-0 font-mono text-2xs leading-[normal] text-faint",
  gvConflict:
    "flex flex-wrap items-center gap-1 border-b border-line bg-active py-1 pr-3 pb-2 pl-[77px]",
  gvConflictTitle: "mr-1 shrink-0 text-2xs leading-[normal] font-semibold text-warn-text",

  // 状态字形
  gvGlyph:
    "w-[14px] shrink-0 text-center font-mono text-xs leading-[normal] font-semibold",
  gvGlyphMod: "text-warn-text",
  gvGlyphAdd: "text-accent",
  gvGlyphDel: "text-danger",
  gvGlyphRen: "text-accent",
  gvGlyphConflict: "text-danger",
  gvGlyphUntracked: "text-faint",

  // diff 正文（折行态原靠 .gv-diff.is-wrap 后代规则，改由 DiffLines 按 wrap 选串）
  gvDiff: `${gvDiffBase} overflow-auto`,
  gvDiffWrap: `${gvDiffBase} overflow-x-hidden overflow-y-auto`,
  gvDiffRow: gvDiffRowBase,
  gvDiffRowWrap: "flex w-auto min-w-0 items-start gap-1 px-2",
  isAdd: "bg-ok-bg",
  isDel: "bg-danger-bg",
  isHunk: "bg-code-block",
  gvDiffGutter:
    "w-10 shrink-0 text-right tabular-nums text-faint select-none",
  gvDiffText: gvDiffTextBase,
  gvDiffTextWrap: "break-words whitespace-pre-wrap",
  gvDiffHunkText: "text-dim",
  gvHunkBtn: "ml-2",
  gvDiffLnLink:
    `p-0 border-none bg-transparent font-[inherit] text-[length:inherit] leading-[inherit] [font-weight:inherit] cursor-pointer ${trans} hover:bg-accent-soft hover:text-accent`,

  // 图片差异（棋盘底渐变走 DiffLines 内联 style，见该文件）
  gvImageDiff: "flex min-h-0 flex-1 flex-col gap-3 overflow-auto p-3",
  gvImagePanel:
    "flex shrink-0 flex-col overflow-hidden border border-line rounded-sm bg-panel",
  gvImageLabel: "shrink-0 border-b border-line px-2 py-1 text-xs leading-[normal] text-dim",
  gvImageCanvas: "flex min-h-24 items-center justify-center bg-base p-3",
  gvImagePreview: "block h-auto max-w-full object-contain",
  gvImageError: "text-xs leading-[normal] text-dim",

  // 历史页
  gvHistoryRow:
    `flex w-full flex-col items-stretch gap-[2px] px-3 py-2 border-none bg-transparent font-[inherit] text-xs leading-[normal] text-left text-ink cursor-pointer ${trans} hover:bg-hover max-[720px]:pointer-coarse:min-h-11`,
  gvHistoryRowSelected:
    `flex w-full flex-col items-stretch gap-[2px] px-3 py-2 border-none bg-active font-[inherit] text-xs leading-[normal] text-left text-ink cursor-pointer ${trans} hover:bg-active max-[720px]:pointer-coarse:min-h-11`,
  gvHistoryTop: "flex min-w-0 items-center gap-1",
  gvHistorySubject:
    "min-w-0 flex-1 overflow-hidden text-xs leading-[normal] font-medium text-ellipsis whitespace-nowrap text-ink max-[1100px]:whitespace-normal",
  gvHistoryMeta: "flex min-w-0 items-center gap-2 text-2xs leading-[normal] text-faint",
  gvHistoryHash: "shrink-0 font-mono text-dim",
  gvHistoryAuthor: "min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap",
  gvHistoryDate: "shrink-0 text-dim",
  gvRefBranch: `${gvRefBase} border-accent-line bg-accent-soft text-accent`,
  gvRefRemote: `${gvRefBase} border-line bg-badge text-dim`,
  gvRefTag: `${gvRefBase} border-warn text-warn-text`,
  gvRefHead: `${gvRefBase} border-line text-dim`,
  gvRefCurrent: `${gvRefBase} border-accent bg-accent text-panel`,
  gvCommitMeta:
    "flex shrink-0 items-center gap-2 border-b border-line px-3 py-2 text-xs leading-[normal] text-dim",
  gvCommitHash: "shrink-0 font-mono font-semibold text-accent",
  gvCommitFullhash:
    "min-w-0 overflow-hidden font-mono text-2xs leading-[normal] text-ellipsis whitespace-nowrap text-faint",
  gvCommitBody:
    "max-h-24 shrink-0 overflow-y-auto border-b border-line px-3 py-2 text-xs leading-[normal] break-words whitespace-pre-wrap text-ink",
  gvCommitSplit: "flex min-h-0 min-w-0 flex-1 max-[1100px]:flex-col",
  gvCommitFilecol:
    "flex min-h-0 w-[260px] shrink-0 flex-col border-r border-line max-[1100px]:max-h-[40%] max-[1100px]:w-auto max-[1100px]:border-r-0 max-[1100px]:border-b",
  gvCommitFilesbar:
    "shrink-0 border-b border-line px-3 py-1 text-2xs leading-[normal] text-dim",
  gvFileRow: gvRowBase,
  gvFileRowSelected: `${gvRowBase} bg-active hover:bg-active`,
  gvFilePath: "min-w-0 flex-1 overflow-hidden text-ellipsis whitespace-nowrap",
  gvCommitDiffcol: "flex min-h-0 min-w-0 flex-1 flex-col",

  // 单列页卡片行
  gvCardRow:
    `flex w-full flex-col items-stretch gap-1 px-3 py-2 border-x-0 border-t-0 border-b border-solid border-b-line bg-transparent font-[inherit] text-xs leading-[normal] text-left text-ink cursor-default ${trans} hover:bg-hover max-[720px]:pointer-coarse:min-h-11`,
  gvCardTop: "flex min-w-0 items-center gap-2",
  gvCardTitle: gvCardTitleBase,
  gvCardTitleAccent:
    "shrink-0 max-w-[70%] overflow-hidden font-mono text-xs leading-[normal] font-semibold text-ellipsis whitespace-nowrap text-accent",
  gvCardTitleEllipsis:
    "min-w-0 max-w-[70%] flex-1 overflow-hidden text-sm leading-[normal] font-semibold text-ellipsis whitespace-nowrap text-ink",
  gvCardDetail: "flex min-w-0 items-center gap-2 text-xs leading-[normal] text-dim",
  gvCardSub: "shrink-0 text-2xs leading-[normal] text-faint",
  gvCardEllipsis: gvCardEllipsisBase,
  gvCardSubEllipsis:
    "min-w-0 flex-1 overflow-hidden text-2xs leading-[normal] text-ellipsis whitespace-nowrap text-dim",
  gvBadgeOk: `${gvBadgeBase} border-transparent bg-ok-bg text-ok`,
  gvBadgeInfo: `${gvBadgeBase} border-transparent bg-accent-soft text-accent`,
  gvBadgeWarn: `${gvBadgeBase} border-warn text-warn-text`,
} as const;
