import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { Branch, Thread, ThreadKind } from "../../types";
import ArchiveSection from "./ArchiveSection";
import { groupArchivedThreads } from "./archiveGroups";

function thread(over: Partial<Thread> & { id: string; branchId: string }): Thread {
  return {
    kind: "worker",
    title: "",
    status: "archived",
    children: [],
    rev: 0,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...over,
  };
}

function branch(id: string, title: string, archived = false): Branch {
  return { id, title, archived, threadIds: [], activeThreadCount: 0, workspaces: [] };
}

// 归档管理分组：顺序跟 branches 走（不是按输入 thread 顺序），未知 Branch 走兜底组不丢数据。
describe("groupArchivedThreads", () => {
  const branches = [branch("b1", "Alpha"), branch("b2", "Beta"), branch("b3", "Gamma")];
  const archived = [
    thread({ id: "t1", branchId: "b2", title: "beta one" }),
    thread({ id: "t2", branchId: "b1", title: "alpha one" }),
    thread({ id: "t3", branchId: "b2", title: "beta two" }),
  ];

  test("分组保持 branches 顺序，组内保持归档输入顺序，空 Branch 不入列", () => {
    const groups = groupArchivedThreads(branches, archived, "");
    expect(groups.map((g) => g.label)).toEqual(["Alpha", "Beta"]);
    expect(groups[0].threads.map((t) => t.id)).toEqual(["t2"]);
    expect(groups[1].threads.map((t) => t.id)).toEqual(["t1", "t3"]);
    expect(groups[0].branch?.id).toBe("b1");
  });

  test("branchId 不在 branches 里的归档 Thread 进兜底组（标签取 branchId），不静默消失", () => {
    const extra = [
      ...archived,
      thread({ id: "t4", branchId: "b_gone", title: "orphan" }),
      thread({ id: "t5", branchId: "", title: "no branch" }),
    ];
    const groups = groupArchivedThreads(branches, extra, "");
    expect(groups.map((g) => g.label)).toEqual(["Alpha", "Beta", "b_gone", "临时 Branch"]);
    const gone = groups.find((g) => g.key === "b_gone");
    expect(gone?.branch).toBeUndefined();
    expect(gone?.threads.map((t) => t.id)).toEqual(["t4"]);
    expect(groups.find((g) => g.key === "")?.threads.map((t) => t.id)).toEqual(["t5"]);
  });

  test("搜索按 Thread 标题/id 与 Branch 标题过滤（大小写不敏感）", () => {
    // Branch 标题命中：整组保留
    const byBranch = groupArchivedThreads(branches, archived, "ALPHA");
    expect(byBranch.map((g) => g.label)).toEqual(["Alpha"]);
    expect(byBranch[0].threads.map((t) => t.id)).toEqual(["t2"]);
    // Thread 标题命中：只留命中的行
    const byTitle = groupArchivedThreads(branches, archived, "two");
    expect(byTitle.map((g) => g.label)).toEqual(["Beta"]);
    expect(byTitle[0].threads.map((t) => t.id)).toEqual(["t3"]);
    // id 命中
    const byId = groupArchivedThreads(branches, archived, "T1");
    expect(byId.map((g) => g.label)).toEqual(["Beta"]);
    expect(byId[0].threads.map((t) => t.id)).toEqual(["t1"]);
    // 无命中 → 空组列表
    expect(groupArchivedThreads(branches, archived, "nope")).toEqual([]);
  });

  test("没有归档 Thread 时返回空列表", () => {
    expect(groupArchivedThreads(branches, [], "")).toEqual([]);
  });
});

// 已归档 Branch 自身也要进归档管理（即使其下暂无归档 Thread），组头据此给「取消归档 Branch」入口。
describe("groupArchivedThreads 已归档 Branch", () => {
  test("已归档 Branch 没有归档 Thread 也成组；活跃空 Branch 仍不占位", () => {
    const brs = [branch("b1", "活跃空"), branch("b2", "已归档空", true)];
    const groups = groupArchivedThreads(brs, [], "");
    expect(groups.map((g) => g.label)).toEqual(["已归档空"]);
    expect(groups[0].branch?.archived).toBe(true);
    expect(groups[0].threads).toEqual([]);
  });

  test("已归档 Branch 保留其下归档 Thread 分组；Branch 标题命中时 0 条 Thread 也保留，未命中且无命中 Thread 则剔除", () => {
    const brs = [branch("b1", "Alpha"), branch("b2", "Archived Beta", true)];
    const archived = [
      thread({ id: "t1", branchId: "b1", title: "alpha one" }),
      thread({ id: "t2", branchId: "b2", title: "beta one" }),
    ];
    expect(groupArchivedThreads(brs, archived, "").map((g) => [g.key, g.threads.length])).toEqual([
      ["b1", 1],
      ["b2", 1],
    ]);
    // Branch 标题命中：整组保留（含 0 条 Thread 的已归档 Branch）。
    expect(groupArchivedThreads([branch("b3", "Empty Archived", true)], archived, "empty").map((g) => g.label)).toEqual([
      "Empty Archived",
    ]);
    // 未命中 Branch 标题且无命中 Thread：剔除。
    expect(groupArchivedThreads([branch("b4", "Other Archived", true)], [], "beta")).toEqual([]);
  });
});

// 归档页工种徽标与侧栏行同口径（同用 KIND_BADGE）：reviewer 档曾误用按钮串 ui.isDanger
// （btnDangerCls 带 min-h-8=32px、py-1.5），把 18px 徽标撑成 32px、归档行从 28px 撑到 40px。
describe("归档行工种徽标不撑行高", () => {
  const badgeTokensOf = (kind: ThreadKind): string[] => {
    const brs = [branch("b1", "Alpha")];
    const archived = [
      thread({ id: "p1", branchId: "b1", title: "父" }),
      thread({ id: "s1", branchId: "b1", title: "子", kind, parentThreadId: "p1" }),
    ];
    const html = renderToStaticMarkup(
      React.createElement(ArchiveSection, {
        branches: brs,
        archivedThreads: archived,
        onUnarchive: () => {},
        onUnarchiveBranch: () => {},
      }),
    );
    const tags = html.match(/<span\b[^>]*>/g) ?? [];
    const badge = tags.find((tag) => tag.includes(`aria-label="工种 ${kind}"`)) ?? "";
    const m = badge.match(/class="([^"]*)"/);
    return m ? m[1].trim().split(/\s+/) : [];
  };

  for (const kind of ["worker", "explorer", "reviewer"] as const) {
    test(`${kind} 徽标不带按钮的高度/内外边距类`, () => {
      const tokens = badgeTokensOf(kind);
      expect(tokens.length).toBeGreaterThan(0);
      expect(tokens).not.toContain("min-h-8");
      expect(tokens).not.toContain("min-h-7"); // 防 ui.iconBtn（min-h-7）这类按钮串漏网
      expect(tokens).not.toContain("py-1.5");
      expect(tokens).not.toContain("px-3");
    });
  }

  test("reviewer 徽标取 danger 配色（不是只有 hover 态）", () => {
    const tokens = badgeTokensOf("reviewer");
    expect(tokens).toContain("bg-danger-bg");
    expect(tokens).toContain("text-danger");
  });
});
