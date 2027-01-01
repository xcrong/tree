import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import BtwPanel from "./BtwPanel";
import type { BtwController } from "../hooks/useBtw";
import type { BtwRecord } from "../types";

function record(id: string, question: string, status: BtwRecord["turns"][number]["status"]): BtwRecord {
  return {
    id,
    threadId: "th_1",
    turns: [{ question, answer: "", status, createdAt: "", updatedAt: "" }],
  };
}

function render(records: BtwRecord[]): string {
  const btw = {
    records,
    activeId: records.length > 0 ? records[records.length - 1].id : null,
    active: records.length > 0 ? records[records.length - 1] : null,
    open: true,
    busy: false,
    running: records.some((r) => r.turns.some((turn) => turn.status === "running")),
    openHistory: () => {},
    closePanel: () => {},
    select: () => {},
    ask: async () => true,
    cancel: async () => {},
    applyEvent: () => {},
    refresh: async () => {},
    transientFor: () => ({ reasoning: "", ticker: "" }),
  } as unknown as BtwController;
  return renderToStaticMarkup(React.createElement(BtwPanel, { btw }));
}

describe("BtwPanel 运行态", () => {
  test("单棵像素树示意在跑，不铺整行树林", () => {
    const html = render([record("r1", "这边在干嘛", "running")]);
    expect(html).toContain("btw-running-tree");
    expect(html).not.toContain("tree-grove");
    expect(html).toContain("思考中…");
  });

  test("运行状态只出现一次：正文与当前历史项不重复标「运行中」", () => {
    const html = render([record("r0", "旧问题", "complete"), record("r1", "这边在干嘛", "running")]);
    expect(html.split("运行中").length - 1).toBe(0);
    // 非当前历史项的状态保留。
    expect(html).toContain("已完成");
  });

  test("按钮走设计系统三态：复制 ghost、取消 danger、追问 primary", () => {
    const html = render([record("r1", "这边在干嘛", "running")]);
    expect(html).toContain("btn-ghost");
    expect(html).toContain("btn-danger");
    expect(html).toContain("btn-primary");
    expect(html).not.toContain("btw-btn");
  });
});
