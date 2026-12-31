import type { ReactNode, SVGProps } from "react";

// 统一描边图标目录：收全仓手写 Icon 函数与行内 svg 的路径（逐个搬自原文件，路径数据不变），
// 规格仍分两套 viewBox（16 方格细线 / 24 方格），由各条目自带 viewBox——调用点只透传原视觉尺寸
// 与原 strokeWidth，避免收敛一次改全站粗细。像素品牌图标（Pixel*/ThreadIcon）不在此目录。
// 新字形图标（chevron/close/arrow-left）按 16 方格、默认 strokeWidth 1.5 的主口径新画。

export type IconName =
  | "archive"
  | "trash"
  | "plus"
  | "minus"
  | "gear"
  | "search"
  | "panel-left"
  | "inbox"
  | "arrow-up"
  | "arrow-down"
  | "git-push"
  | "git-pull"
  | "stop"
  | "pause"
  | "play"
  | "sun"
  | "moon"
  | "monitor"
  | "terminal"
  | "terminal-split"
  | "expand"
  | "maximize"
  | "minimize"
  | "chevron-right"
  | "chevron-down"
  | "check"
  | "folder"
  | "folder-open"
  | "file"
  | "close"
  | "arrow-left"
  | "refresh"
  | "text-wrap"
  | "side-question";

interface IconDef {
  viewBox: string;
  /** 缺省描边图标（fill none + currentColor）；仅 stop 为实心填充。 */
  fill?: string;
  stroke?: string;
  children: ReactNode;
}

const DEFS: Record<IconName, IconDef> = {
  // Sidebar ArchiveIcon（16 / 原 1.5）
  archive: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <rect x="2" y="2.5" width="12" height="3" rx="0.5" />
        <path d="M3 5.5V13.5H13V5.5" />
        <line x1="6.5" y1="9" x2="9.5" y2="9" />
      </>
    ),
  },
  // Sidebar TrashIcon（16 / 原 1.5）
  trash: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <path d="M2.5 4h11" />
        <path d="M6 4V2.5h4V4" />
        <path d="M4.5 4l.8 9.5h5.4L11.5 4" />
        <line x1="7" y1="6.5" x2="7" y2="11" />
        <line x1="9" y1="6.5" x2="9" y2="11" />
      </>
    ),
  },
  // Sidebar PlusIcon（16 / 原 1.5）
  plus: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <line x1="8" y1="3" x2="8" y2="13" />
        <line x1="3" y1="8" x2="13" y2="8" />
      </>
    ),
  },
  // 取消暂存（Git 变更行图标钮，与 plus 同 16 方格口径）
  minus: {
    viewBox: "0 0 16 16",
    children: <line x1="3" y1="8" x2="13" y2="8" />,
  },
  // Sidebar GearIcon 与品牌行行内齿轮 svg（24 / 原 2）
  gear: {
    viewBox: "0 0 24 24",
    children: (
      <>
        <circle cx="12" cy="12" r="3" />
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 0 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
      </>
    ),
  },
  // Sidebar 品牌行搜索行内 svg（16 / 原 1.5）
  search: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <circle cx="7" cy="7" r="4.5" />
        <line x1="10.5" y1="10.5" x2="14" y2="14" />
      </>
    ),
  },
  // Sidebar 品牌行收起侧栏行内 svg（16 / 原 1.5；竖线在左故为 panel-left）
  "panel-left": {
    viewBox: "0 0 16 16",
    children: (
      <>
        <rect x="1.5" y="1.5" width="13" height="13" rx="2" />
        <line x1="6" y1="1.5" x2="6" y2="14.5" />
      </>
    ),
  },
  // 收件箱入口（16 方格 / 1.5）：托盘开口 + 入槽折线（收起轨与移动端顶栏共用）
  inbox: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <path d="M2.5 8 4 3.5h8L13.5 8" />
        <path d="M2.5 8h3l1 1.5h3l1-1.5h3v3.6a.9.9 0 0 1-.9.9H3.4a.9.9 0 0 1-.9-.9z" />
      </>
    ),
  },
  // StatusBar ArrowUpIcon（24 / 原 2，尺寸 12）
  "arrow-up": {
    viewBox: "0 0 24 24",
    children: <path d="M12 19V5M5 12l7-7 7 7" />,
  },
  // StatusBar ArrowDownIcon（24 / 原 2，尺寸 12）
  "arrow-down": {
    viewBox: "0 0 24 24",
    children: <path d="M12 5v14M19 12l-7 7-7-7" />,
  },
  // StatusBar PushIcon（24 / 原 2，尺寸 12；带底线落盘箭头，与计数箭头区分）
  "git-push": {
    viewBox: "0 0 24 24",
    children: (
      <>
        <path d="M12 16V4M6 10l6-6 6 6" />
        <path d="M4 20h16" />
      </>
    ),
  },
  // StatusBar PullIcon（24 / 原 2，尺寸 12）
  "git-pull": {
    viewBox: "0 0 24 24",
    children: (
      <>
        <path d="M12 4v12M6 10l6 6 6-6" />
        <path d="M4 20h16" />
      </>
    ),
  },
  // StatusBar 停止钮行内实心方块 svg（24，尺寸 12，无描边）
  stop: {
    viewBox: "0 0 24 24",
    fill: "currentColor",
    stroke: "none",
    children: <rect x="6" y="6" width="12" height="12" />,
  },
  // StatusBar 暂停/继续钮（16 方格，尺寸 12）
  pause: {
    viewBox: "0 0 16 16",
    fill: "currentColor",
    stroke: "none",
    children: (
      <>
        <rect x="4" y="3" width="2.5" height="10" />
        <rect x="9.5" y="3" width="2.5" height="10" />
      </>
    ),
  },
  play: {
    viewBox: "0 0 16 16",
    fill: "currentColor",
    stroke: "none",
    children: <path d="M4.5 3l8 5-8 5z" />,
  },
  // Settings ThemeSunIcon（24 / 原 1.8，尺寸 20；设置页接线留待后续包，本包只收目录）
  sun: {
    viewBox: "0 0 24 24",
    children: (
      <>
        <circle cx="12" cy="12" r="4" />
        <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
      </>
    ),
  },
  // Settings ThemeMoonIcon（24 / 原 1.8，尺寸 20；接线留待后续包）
  moon: {
    viewBox: "0 0 24 24",
    children: <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />,
  },
  // Settings ThemeSystemIcon（24 / 原 1.8，尺寸 20；接线留待后续包）
  monitor: {
    viewBox: "0 0 24 24",
    children: (
      <>
        <rect x="2.5" y="4" width="19" height="13" rx="2" />
        <path d="M8 21h8M12 17v4" />
      </>
    ),
  },
  // MainTabs TerminalIcon（16 / 原 1.5）
  terminal: {
    viewBox: "0 0 16 16",
    children: (
      <>
        <rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
        <path d="M5 6.5 L7 8.5 L5 10.5" />
        <line x1="8.5" y1="11" x2="11.5" y2="11" />
      </>
    ),
  },
  // RightTerminalPanel TerminalSplitIcon（16 / 原 1.5）
  "terminal-split": {
    viewBox: "0 0 16 16",
    children: (
      <>
        <rect x="1.5" y="1.5" width="13" height="13" rx="2" />
        <line x1="1.5" y1="8" x2="14.5" y2="8" />
        <path d="M5 4.3 L6.8 6 L5 7.7" />
      </>
    ),
  },
  // tailInputParts 图片放大行内 svg（16 / 原 1.8，尺寸 11）
  expand: {
    viewBox: "0 0 16 16",
    children: <path d="M9.5 3H3v6.5M6.5 13H13V6.5M3 3l4 4M13 13l-4-4" />,
  },
  // MainTabs 全屏钮进全屏（24 方格，Feather maximize 路径；调用点 size 16 / strokeWidth 2）
  maximize: {
    viewBox: "0 0 24 24",
    children: <path d="M8 3H5a2 2 0 0 0-2 2v3m18 0V5a2 2 0 0 0-2-2h-3m0 18h3a2 2 0 0 0 2-2v-3M3 16v3a2 2 0 0 0 2 2h3" />,
  },
  // MainTabs 全屏钮退出全屏（24 方格，Feather minimize 路径）
  minimize: {
    viewBox: "0 0 24 24",
    children: <path d="M8 3v3a2 2 0 0 1-2 2H3m18 0h-3a2 2 0 0 1-2-2V3m0 18v-3a2 2 0 0 1 2-2h3M3 16h3a2 2 0 0 1 2 2v3" />,
  },
  // 字形 › 的图标形（16 方格新画；› 原靠按钮 CSS rotate 90deg 表展开，图标同口径）
  "chevron-right": {
    viewBox: "0 0 16 16",
    children: <path d="M6 3l5 5-5 5" />,
  },
  // 字形 ⌄ 的图标形（16 方格新画，供后续包替换折叠箭头文本时直用）
  "chevron-down": {
    viewBox: "0 0 16 16",
    children: <path d="M3 6l5 5 5-5" />,
  },
  // 字形 ✓ 的图标形（16 方格新画）
  check: {
    viewBox: "0 0 16 16",
    children: <path d="M3 8.5l3.2 3L13 4.5" />,
  },
  // Git 变更目录树：文件夹折叠态 / 展开态（16 方格新画，与 chevron 同口径）
  folder: {
    viewBox: "0 0 16 16",
    children: <path d="M2 4h4l1.3 1.6H13a1 1 0 0 1 1 1V12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z" />,
  },
  "folder-open": {
    viewBox: "0 0 16 16",
    children: (
      <>
        <path d="M2 7V4h4l1.3 1.6H13V7" />
        <path d="M2 7h12l-1.8 5H3.8z" />
      </>
    ),
  },
  // 工作区文件行（16 方格新画，与 folder 同口径）
  file: {
    viewBox: "0 0 16 16",
    children: <path d="M4 2h5l3 3v9H4zM9 2v3h3" />,
  },
  // 字形 × 关闭钮的图标形（16 方格新画）
  close: {
    viewBox: "0 0 16 16",
    children: <path d="M3.5 3.5l9 9M12.5 3.5l-9 9" />,
  },
  // 字形 ← 回父链接的图标形（16 方格新画）
  "arrow-left": {
    viewBox: "0 0 16 16",
    children: <path d="M13 8H3M7 4L3 8l4 4" />,
  },
  // Git 视图状态栏刷新钮（24 方格，Feather refresh-cw 路径；调用点 size 14 / strokeWidth 2）
  refresh: {
    viewBox: "0 0 24 24",
    children: (
      <>
        <path d="M23 4v6h-6M1 20v-6h6" />
        <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
      </>
    ),
  },
  // Git 视图折行开关（24 方格，Lucide wrap-text 路径；调用点 size 14 / strokeWidth 2）
  "text-wrap": {
    viewBox: "0 0 24 24",
    children: (
      <>
        <line x1="3" y1="6" x2="21" y2="6" />
        <path d="M3 12h15a3 3 0 1 1 0 6h-4" />
        <path d="M16 16l-2 2 2 2" />
        <line x1="3" y1="18" x2="10" y2="18" />
      </>
    ),
  },
  // 旁路提问（/btw）底栏入口（16 方格 / 默认 1.5）：气泡 + 问号
  "side-question": {
    viewBox: "0 0 16 16",
    children: (
      <>
        <path d="M2.5 3.5a1 1 0 0 1 1-1h9a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H7.5l-3 2.5v-2.5h-1a1 1 0 0 1-1-1z" />
        <path d="M6.2 5.6a1.8 1.8 0 0 1 3.4.6c0 1.1-1.6 1.2-1.6 2.1" />
        <line x1="8" y1="9.3" x2="8" y2="9.4" />
      </>
    ),
  },
};

interface IconProps extends Omit<SVGProps<SVGSVGElement>, "name"> {
  name: IconName;
  /** 边长 px（width=height）；缺省 16，调用点按原视觉尺寸透传（11/12/20 等）。 */
  size?: number | string;
  /** 缺省 1.5；24 方格老图标的历史粗细由调用点显式透传（gear/箭头为 2、主题图标为 1.8）。 */
  strokeWidth?: number | string;
}

/** 纯装饰图标：默认 aria-hidden 不抢读屏，钮的 aria-label/title 仍由调用方按钮承担；
 *  svgProps 排在默认值之后，个别场景可覆盖（如确需 role 的图标）。 */
export function Icon({ name, size = 16, strokeWidth = 1.5, style, ...svgProps }: IconProps) {
  const def = DEFS[name];
  return (
    <svg
      viewBox={def.viewBox}
      width={size}
      height={size}
      fill={def.fill ?? "none"}
      stroke={def.stroke ?? "currentColor"}
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
      style={{ verticalAlign: "middle", ...style }}
      {...svgProps}
    >
      {def.children}
    </svg>
  );
}
