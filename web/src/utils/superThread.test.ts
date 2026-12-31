import { describe, expect, test } from "bun:test";
import type { Thread } from "../types";
import { findSuperThread, isSuperThread, superDotOf, withoutSuperThreads } from "./superThread";

function thread(id: string, opts?: Partial<Thread>): Thread {
  return {
    id,
    branchId: "br_1",
    kind: "worker",
    title: id,
    status: "pending",
    children: [],
    rev: 0,
    summary: "",
    workspaces: [],
    thinkingEffort: "",
    ...opts,
  };
}

const superThread = thread("th_super", { kind: "super", branchId: "", title: "Super Tree" });

describe("isSuperThread / findSuperThread", () => {
  test("只认 kind=super，undefined/null 回 false", () => {
    expect(isSuperThread(superThread)).toBe(true);
    expect(isSuperThread(thread("th_1"))).toBe(false);
    expect(isSuperThread(thread("th_2", { kind: "explorer" }))).toBe(false);
    expect(isSuperThread(undefined)).toBe(false);
    expect(isSuperThread(null)).toBe(false);
  });

  test("并集里找得到 Super；没有时回 undefined（启动降级无入口）", () => {
    expect(findSuperThread([thread("th_1"), superThread])?.id).toBe("th_super");
    expect(findSuperThread([thread("th_1")])).toBeUndefined();
    expect(findSuperThread([])).toBeUndefined();
  });
});

describe("withoutSuperThreads", () => {
  test("普通面过滤掉 Super 且保持原序（树/归档/搜索/计数/收件箱共用）", () => {
    const list = [thread("th_1"), superThread, thread("th_2", { status: "archived" })];
    expect(withoutSuperThreads(list).map((t) => t.id)).toEqual(["th_1", "th_2"]);
  });

  test("无 Super 时原样返回保引用（不触发无谓重渲）", () => {
    const list = [thread("th_1")];
    expect(withoutSuperThreads(list)).toBe(list);
  });
});

describe("superDotOf", () => {
  test("等你紫优先于未读失败红；paused 同 waiting", () => {
    expect(superDotOf({ status: "failed", unread: true, needsUser: true })).toBe("waiting");
    expect(superDotOf({ status: "paused" })).toBe("waiting");
  });

  test("未读失败红、未读完成 accent 点、running 呼吸", () => {
    expect(superDotOf({ status: "failed", unread: true })).toBe("failed");
    expect(superDotOf({ status: "succeeded", unread: true })).toBe("unread");
    expect(superDotOf({ status: "running" })).toBe("running");
  });

  test("已读终态/空闲不亮点（已读失败不常驻红点）", () => {
    expect(superDotOf({ status: "failed" })).toBeNull();
    expect(superDotOf({ status: "succeeded" })).toBeNull();
    expect(superDotOf({ status: "pending" })).toBeNull();
  });
});
