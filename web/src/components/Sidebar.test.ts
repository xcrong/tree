import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { Branch, Thread, ThreadKind } from "../types";
import Sidebar, { clampSidebarWidth } from "./Sidebar";

// 侧栏宽度夹紧：默认 260、上下限 180–480；未存过（0/NaN/Infinity）回默认而不是下限。
describe("clampSidebarWidth", () => {
  test("非有限值与未存过回默认 260（不是下限 180）", () => {
    expect(clampSidebarWidth(0)).toBe(260);
    expect(clampSidebarWidth(-10)).toBe(260);
    expect(clampSidebarWidth(Number.NaN)).toBe(260);
    expect(clampSidebarWidth(Number.POSITIVE_INFINITY)).toBe(260);
  });

  test("区间内取整保留，越界收到 180–480", () => {
    expect(clampSidebarWidth(260)).toBe(260);
    expect(clampSidebarWidth(321.4)).toBe(321);
    expect(clampSidebarWidth(179)).toBe(180);
    expect(clampSidebarWidth(481)).toBe(480);
    expect(clampSidebarWidth(10000)).toBe(480);
  });
});

// Branch 行 chevron 方向：.chev 基础图标是 chevron-right，展开态靠 .open rotate(90deg) 变成 down。
// 回归锁定：CSS Modules 迁移（9123819）曾把条件写反——展开反而不带 open、折叠反而带，图标与 aria-expanded 相反。
type Globals = { window?: unknown; localStorage?: unknown };

const branchMain: Branch = { id: "b1", title: "main", archived: false, threadIds: [], activeThreadCount: 0, workspaces: [] };

function renderSidebarHtml(branches: Branch[], threads: Thread[], openBranchIds: string[]): string {
  const g = globalThis as unknown as Globals;
  const prevWindow = g.window;
  const prevStorage = g.localStorage;
  const mem = new Map<string, string>();
  // 假 localStorage/window 只够 Sidebar 渲染跑通（读折叠态、matchMedia 判移动端），渲染完立刻还原。
  g.localStorage = {
    getItem: (k: string) => (mem.has(k) ? mem.get(k) : null),
    setItem: (k: string, v: string) => void mem.set(k, String(v)),
    removeItem: (k: string) => void mem.delete(k),
  };
  g.window = {
    location: { pathname: "/" },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  };
  try {
    return renderToStaticMarkup(
      React.createElement(Sidebar, {
        branches,
        threads,
        selectedBranchId: branches[0]?.id ?? "",
        selectedThreadId: "",
        onSelectThread: () => {},
        onCreateThread: () => {},
        openBranchIds,
        onToggleBranch: () => {},
        onCreateBranch: () => {},
        sidebarOpen: true,
        onToggleSidebar: () => {},
        onOpenSettings: () => {},
        sidebarWidth: 260,
        onResizeSidebar: () => {},
        onDelete: () => {},
        onDeleteBranch: () => {},
        onArchiveBranch: () => {},
        onArchive: () => {},
        archivedThreads: [],
        inbox: [],
        inboxOpen: false,
        onInboxOpenChange: () => {},
        onMarkSeen: () => {},
        onMarkAll: () => {},
      }),
    );
  } finally {
    if (prevWindow === undefined) delete g.window;
    else g.window = prevWindow;
    if (prevStorage === undefined) delete g.localStorage;
    else g.localStorage = prevStorage;
  }
}

function renderBranchChevronButton(openBranchIds: string[]): string {
  const html = renderSidebarHtml([branchMain], [], openBranchIds);
  // 取 Branch 行的 chevron 按钮（全页唯一 class 含 chev 的 button）；无匹配返回空串让断言报错。
  const tags = html.match(/<button\b[^>]*>/g) ?? [];
  return tags.find((tag) => /class="[^"]*\bchev\b/.test(tag)) ?? "";
}

describe("Branch 行 chevron 开合方向", () => {
  test("展开（aria-expanded=true）带 open 类：chevron-right 转成 down", () => {
    const btn = renderBranchChevronButton(["b1"]);
    expect(btn).toContain('aria-expanded="true"');
    expect(btn).toContain('class="chev '); // 标记类 + 工具类串
    expect(btn).toContain(' open"'); // open 标记在类串末尾
  });

  test("折叠（aria-expanded=false）不带 open 类：保持 chevron-right", () => {
    const btn = renderBranchChevronButton([]);
    expect(btn).toContain('aria-expanded="false"');
    expect(btn).toContain('class="chev ');
    expect(btn).not.toContain(' open"'); // [&.open] 变体 token 不算带 open 标记
  });
});

// 工种徽标只该取「配色」：reviewer 曾把按钮串 ui.isDanger（btnDangerCls 带 min-h-8=32px、py-1.5）
// 当徽标色用，徽标被撑到 32px、行高从 28px 变 38px，侧栏里 reviewer SubThread 行看起来间距异常。
describe("SubThread 工种徽标不撑行高", () => {
  const mkThread = (over: Partial<Thread> & Pick<Thread, "id" | "kind">): Thread => ({
    branchId: "b1",
    title: over.id,
    status: "succeeded",
    children: [],
    rev: 0,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...over,
  });
  const badgeOf = (kind: ThreadKind): string[] => {
    const parent = mkThread({ id: "t1", kind: "worker", title: "父" });
    const sub = mkThread({ id: "t2", kind, title: "子", parentThreadId: "t1" });
    const html = renderSidebarHtml([branchMain], [parent, sub], ["b1"]);
    const tags = html.match(/<span\b[^>]*>/g) ?? [];
    const badge = tags.find((tag) => tag.includes(`aria-label="工种 ${kind}"`)) ?? "";
    const m = badge.match(/class="([^"]*)"/);
    return m ? m[1].trim().split(/\s+/) : [];
  };

  for (const kind of ["worker", "explorer", "reviewer"] as const) {
    test(`${kind} 徽标不带按钮的高度/内外边距类`, () => {
      const tokens = badgeOf(kind);
      expect(tokens.length).toBeGreaterThan(0);
      expect(tokens).not.toContain("min-h-8");
      expect(tokens).not.toContain("min-h-7"); // 防 ui.iconBtn（min-h-7）这类按钮串漏网
      expect(tokens).not.toContain("py-1.5");
      expect(tokens).not.toContain("px-3");
    });
  }

  test("reviewer 徽标取 danger 配色（不是只有 hover 态）", () => {
    const tokens = badgeOf("reviewer");
    expect(tokens).toContain("bg-danger-bg");
    expect(tokens).toContain("text-danger");
  });
});

describe("Branch 行归档按钮", () => {
  test("空闲 Branch 渲染可点的归档按钮（aria-label 带 Branch 名）", () => {
    const html = renderSidebarHtml([branchMain], [], []);
    const tags = html.match(/<button\b[^>]*>/g) ?? [];
    const btn = tags.find((tag) => tag.includes('aria-label="归档 Branch main"')) ?? "";
    expect(btn).not.toBe("");
    // 只认真正的 disabled 属性（class 里的 disabled: 工具类不算）。
    expect(btn).not.toMatch(/ disabled(?==|\s|>|$)/);
  });

  test("Branch 下有 running Thread 时归档按钮禁用（与删除同口径）", () => {
    const th: Thread = {
      id: "t1", branchId: "b1", kind: "worker", title: "跑", status: "running",
      children: [], rev: 0, summary: "", workspaces: [], thinkingEffort: "",
    };
    const html = renderSidebarHtml([branchMain], [th], ["b1"]);
    const tags = html.match(/<button\b[^>]*>/g) ?? [];
    const btn = tags.find((tag) => tag.includes('aria-label="归档 Branch（运行中不可归档）"')) ?? "";
    expect(btn).not.toBe("");
    expect(btn).toMatch(/ disabled(?==|\s|>|$)/);
  });
});
