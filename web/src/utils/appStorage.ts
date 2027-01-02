import { log } from "../log";

// App 持久化键与本地存储小工具：从 App.tsx 抽出，保证单文件 <1000 行红线。
// 选中/展开/侧栏均经 localStorage 落盘，读失败只记日志不抛。
// 选中持久化：刷新后回到上次浏览的 Thread，不再强制回首个。
export const SEL_THREAD_KEY = "tree.selectedThreadId";
// 展开态持久化：多个 Branch并存，刷新后恢复森林开合。
export const OPEN_BRANCHES_KEY = "tree.openBranches";
// 侧栏开合："0"=收起只留图标轨，缺省展开。
export const SIDEBAR_KEY = "tree.sidebarOpen";
// 侧栏展开宽度（px）：拖拽把手改宽后落盘，非法值回默认 260（见 Sidebar.clampSidebarWidth）。
export const SIDEBAR_WIDTH_KEY = "tree.sidebarWidth";
// Branches 区整体折叠（侧栏视图偏好；状态计数汇总行折叠时仍可见）。
export const BRANCHES_COLLAPSED_KEY = "tree.branchesCollapsed";
// 右侧终端面板宽度（px）：拖拽改宽后落盘，非法值回默认 440（见 RightTerminalPanel.clampRightPanelWidth）。
// 开合状态不走这里：它在 mainView 的 tabsByThread 里按 Thread 存（Thread 间隔离）。
export const RIGHT_PANEL_WIDTH_KEY = "tree.rightPanelWidth";
// 「文件」分栏左侧工作区树宽度（px）：拖拽分隔条改宽后落盘，非法值回默认 280（见 FilesPane.clampTreeWidth）。
export const FILES_PANE_WIDTH_KEY = "tree.filesPaneWidth";

// 编辑器内置斜杠命令：允许前导空白（开头空格不再被剥除，仍要能触发）。
// /new 后跟空白+参数一律忽略（大小写敏感）；/compact 大小写不敏感。
// /btw 后跟问题文本=旁路提问（不进主对话），裸 /btw=打开侧问历史面板。
// /queue 后跟提示词=跑中排进唤醒队列等本轮跑完再起新 turn，空闲直接发送（大小写敏感，同 /new /btw）。
// 判定前首个 text 块已 trim，^\s* 兼容 trim 之外的空白/缩进写法。
export const RE_BUILTIN_NEW = /^\s*\/new(?:\s|$)/;
export const RE_BUILTIN_COMPACT = /^\s*\/compact(?:\s|$)/i;
export const RE_BUILTIN_BTW = /^\s*\/btw(?:\s|$)/;
export const RE_BUILTIN_QUEUE = /^\s*\/queue(?:\s|$)/;

// localStorage 带 try/catch + 日志的读写底座：全仓直连一律走这里（读失败回默认、写失败只记日志）。
export function readString(key: string): string {
  try {
    const v = localStorage.getItem(key);
    return typeof v === "string" ? v : "";
  } catch (e) {
    log.warn("storage.read_failed", "本地存储读取失败，返回空 key=" + key, e);
    return "";
  }
}

export function writeString(key: string, value: string): void {
  try {
    localStorage.setItem(key, value);
  } catch (e) {
    log.warn("storage.write_failed", "本地存储写入失败 key=" + key, e);
  }
}

// 读 JSON 并按 decode 校验形状：缺失/解析失败/decode 抛错一律回 fallback（不信任存储里的任意形状）。
export function readJson<T>(key: string, decode: (v: unknown) => T, fallback: T): T {
  const raw = readString(key);
  if (raw === "") return fallback;
  try {
    return decode(JSON.parse(raw));
  } catch (e) {
    log.warn("storage.json_read_failed", "本地存储 JSON 读取/解析失败，回退默认 key=" + key, e);
    return fallback;
  }
}

export function writeJson(key: string, value: unknown): void {
  writeString(key, JSON.stringify(value));
}

function strList(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
}

// 字符串数组（如展开态 Branch id 列表）：缺失/脏形状回空数组。
export function readStringList(key: string): string[] {
  return readJson(key, strList, []);
}
