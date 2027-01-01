import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { Branch, Thread } from "../types";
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

function renderBranchChevronButton(openBranchIds: string[]): string {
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
  const branch: Branch = { id: "b1", title: "main", threadIds: [], activeThreadCount: 0, workspaces: [] };
  const threads: Thread[] = [];
  try {
    const html = renderToStaticMarkup(
      React.createElement(Sidebar, {
        branches: [branch],
        threads,
        selectedBranchId: branch.id,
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
        onArchive: () => {},
        archivedThreads: [],
        inbox: [],
        inboxOpen: false,
        onInboxOpenChange: () => {},
        onMarkSeen: () => {},
        onMarkAll: () => {},
      }),
    );
    // 取 Branch 行的 chevron 按钮（全页唯一 class 含 chev 的 button）；无匹配返回空串让断言报错。
    const tags = html.match(/<button\b[^>]*>/g) ?? [];
    return tags.find((tag) => /class="[^"]*\bchev\b/.test(tag)) ?? "";
  } finally {
    if (prevWindow === undefined) delete g.window;
    else g.window = prevWindow;
    if (prevStorage === undefined) delete g.localStorage;
    else g.localStorage = prevStorage;
  }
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
