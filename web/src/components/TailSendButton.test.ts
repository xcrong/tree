import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import TailSendButton, { isNoHoverDevice } from "./TailSendButton";

// 假 window 只带 matchMedia：发送钮的设备门禁是唯一依赖，渲染完立刻还原，免得串到别的用例。
type WindowStub = { window?: { matchMedia(query: string): { matches: boolean } } };

function renderWithHoverNone(
  hoverNone: boolean,
  props?: Partial<{ running: boolean; disabled: boolean }>,
): string {
  const g = globalThis as unknown as WindowStub;
  const prev = g.window;
  g.window = { matchMedia: (query) => ({ matches: query === "(hover: none)" && hoverNone }) };
  try {
    return renderToStaticMarkup(
      React.createElement(TailSendButton, {
        running: false,
        disabled: false,
        onSend: () => {},
        ...props,
      }),
    );
  } finally {
    if (prev === undefined) delete g.window;
    else g.window = prev;
  }
}

describe("TailSendButton 设备门禁", () => {
  // 回归锁定：8fdcb5c 曾删掉设备判定，桌面端尾输入冒出一个发送钮，破坏「尾输入就是纯编辑器」的体验。
  test("桌面端（有 hover）不挂发送钮：连 DOM 都不出", () => {
    const html = renderWithHoverNone(false);
    expect(html).toBe("");
  });

  test("(hover: none) 设备（手机/平板）渲染发送钮，可用态与文案随 props", () => {
    const idle = renderWithHoverNone(true);
    expect(idle).toContain('class="tail-send-btn '); // 标记类 + 工具类串
    expect(idle).toContain("发送");
    expect(idle).not.toContain(' disabled=""'); // disabled: 变体 token 不算禁用属性

    expect(renderWithHoverNone(true, { disabled: true })).toContain(' disabled=""');

    const running = renderWithHoverNone(true, { running: true });
    expect(running).toContain("转向");
    expect(running).toContain('aria-label="转向：取消当前运行并改发这条"');
  });

  test("无 window（SSR/无 DOM 环境）按桌面口径不出发送钮", () => {
    const g = globalThis as unknown as WindowStub;
    const prev = g.window;
    g.window = undefined;
    try {
      expect(isNoHoverDevice()).toBe(false);
    } finally {
      if (prev === undefined) delete g.window;
      else g.window = prev;
    }
  });

  test("判据固定读 (hover: none)：桌面常见的 hover 查询不算数", () => {
    const g = globalThis as unknown as WindowStub;
    const prev = g.window;
    const queries: string[] = [];
    g.window = {
      matchMedia: (query) => {
        queries.push(query);
        return { matches: true };
      },
    };
    try {
      isNoHoverDevice();
    } finally {
      if (prev === undefined) delete g.window;
      else g.window = prev;
    }
    expect(queries).toEqual(["(hover: none)"]);
  });
});
