import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import MainTabs from "./MainTabs";
import type { ThreadTabs } from "../utils/mainView";

// Super Tree 终端入口可见性：Super（threadOnly）无 Branch/workspace，只藏 diff/files Tab 与
// ＋ 菜单的「文件」项；终端 Tab、＋ 钮、右侧面板开关照常渲染。普通 Thread（threadOnly=false）全都有。
type Globals = { document?: unknown };

// 所有 Tab 都在（模拟落盘记忆里 diff/files/terminal 都开过），最坏情况下看条件是否真把它们挡住。
const ALL_TABS: ThreadTabs = {
  diff: true,
  files: true,
  terminals: ["terminal:1"],
  nextTerminal: 2,
  active: "terminal:1",
  panelOpen: false,
};

function renderMainTabs(threadOnly: boolean): string {
  const g = globalThis as unknown as Globals;
  const prevDoc = g.document;
  // MainTabs 渲染期读 document.fullscreenElement / fullscreenEnabled：静态渲染只给它最小桩。
  g.document = { fullscreenElement: null, fullscreenEnabled: true, addEventListener() {}, removeEventListener() {} };
  try {
    return renderToStaticMarkup(
      React.createElement(MainTabs, {
        tabs: ALL_TABS,
        git: null,
        onActivate: () => {},
        onClose: () => {},
        onAddTerminal: () => {},
        onOpenFiles: () => {},
        threadOnly,
        onToggleRightPanel: () => {},
        canToggleRightPanel: true,
      }),
    );
  } finally {
    if (prevDoc === undefined) delete g.document;
    else g.document = prevDoc;
  }
}

describe("MainTabs Super 终端入口", () => {
  test("threadOnly：保留终端 Tab、＋ 钮与右侧面板开关，只藏 diff/files Tab", () => {
    const html = renderMainTabs(true);
    expect(html).toContain("关闭终端");
    expect(html).toContain('aria-label="新建或浏览"');
    expect(html).toContain('aria-label="右侧终端面板开关"');
    expect(html).not.toContain("关闭Git");
    expect(html).not.toContain("关闭文件");
  });

  test("非 threadOnly：diff/files/terminal Tab 与右侧面板开关全在", () => {
    const html = renderMainTabs(false);
    expect(html).toContain("关闭Git");
    expect(html).toContain("关闭文件");
    expect(html).toContain("关闭终端");
    expect(html).toContain('aria-label="新建或浏览"');
    expect(html).toContain('aria-label="右侧终端面板开关"');
  });
});
