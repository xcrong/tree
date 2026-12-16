import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import { insertIntoThread, registerTailInsert } from "./tailInsert";
import { blockToPromptText, persistThreadDraft, tailDrafts, type Doc } from "./tailDrafts";

// insertIntoThread 的未挂载回落路径会顺带 persistThreadDraft（真 fetch 打后端草稿口）；
// 测试里把 fetch 收成空 Thread 响应，只验「store 写了什么 + 落盘请求发了没」，不打真网络。
const realFetch = globalThis.fetch;
const fetchUrls: string[] = [];
const usedTids: string[] = [];

beforeEach(() => {
  fetchUrls.length = 0;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    fetchUrls.push(String(input));
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = realFetch;
  for (const tid of usedTids.splice(0)) tailDrafts.drop(tid);
});

function use(tid: string): string {
  usedTids.push(tid);
  tailDrafts.drop(tid);
  return tid;
}

function texts(doc: Doc | undefined): string[] {
  return (doc?.content ?? []).map((n) => blockToPromptText(n));
}

function paraDoc(text: string): Doc {
  return { type: "doc", content: [{ type: "paragraph", content: [{ type: "text", text }] }] };
}

describe("insertIntoThread 分流", () => {
  test("有注册器且返回 true：只进编辑器（假注册器收到文本），不写 store", () => {
    const tid = use("th_ins_mounted");
    tailDrafts.save(tid, paraDoc("已有草稿"));
    const seen: string[] = [];
    const unsub = registerTailInsert(tid, (text) => {
      seen.push(text);
      return true;
    });
    insertIntoThread(tid, "> 引用原文");
    unsub();
    expect(seen).toEqual(["> 引用原文"]);
    // store 保持原样：已挂载路径由编辑器 onUpdate 落盘，没有第二份副本进 store。
    expect(texts(tailDrafts.load(tid))).toEqual(["已有草稿"]);
  });

  test("注册器返回 false：回落 store 追加（空段分隔）", () => {
    const tid = use("th_ins_false");
    tailDrafts.save(tid, paraDoc("已有"));
    const unsub = registerTailInsert(tid, () => false);
    insertIntoThread(tid, "追加");
    unsub();
    const doc = tailDrafts.load(tid);
    expect(doc?.content?.map((n) => n.type)).toEqual(["paragraph", "paragraph", "paragraph"]);
    expect(texts(doc)).toEqual(["已有", "", "追加"]);
  });

  test("无注册器：写 store 且确实发草稿落盘请求", async () => {
    const tid = use("th_ins_store");
    insertIntoThread(tid, "终端输出：\n```text\nlog\n```");
    expect(texts(tailDrafts.load(tid))).toEqual(["终端输出：\n```text\nlog\n```"]);
    // 串行落盘队列里等到这次 PUT 真正发出去为止。
    await persistThreadDraft(tid, tailDrafts.load(tid));
    expect(fetchUrls.some((u) => u.includes(`/api/threads/${tid}/draft`))).toBe(true);
  });

  test("退订后回落 store：已退订的注册器不再被调", () => {
    const tid = use("th_ins_unsub");
    let calls = 0;
    const unsub = registerTailInsert(tid, () => {
      calls += 1;
      return true;
    });
    unsub();
    insertIntoThread(tid, "退订后文本");
    expect(calls).toBe(0);
    expect(texts(tailDrafts.load(tid))).toEqual(["退订后文本"]);
  });

  test("后注册覆盖先注册：先的退订不误删现行注册", () => {
    const tid = use("th_ins_overwrite");
    const seenA: string[] = [];
    const seenB: string[] = [];
    const unsubA = registerTailInsert(tid, (t) => {
      seenA.push(t);
      return true;
    });
    const unsubB = registerTailInsert(tid, (t) => {
      seenB.push(t);
      return true;
    });
    unsubA();
    insertIntoThread(tid, "给现行");
    unsubB();
    expect(seenA).toEqual([]);
    expect(seenB).toEqual(["给现行"]);
    expect(tailDrafts.load(tid)).toBeUndefined();
  });

  test("注册不串thread：给别的 thread 的文本只进它自己的 store", () => {
    const tidA = use("th_ins_a");
    const tidB = use("th_ins_b");
    let calls = 0;
    const unsub = registerTailInsert(tidA, () => {
      calls += 1;
      return true;
    });
    insertIntoThread(tidB, "乙");
    unsub();
    expect(calls).toBe(0);
    expect(tailDrafts.load(tidA)).toBeUndefined();
    expect(texts(tailDrafts.load(tidB))).toEqual(["乙"]);
  });

  test("空文本不入：不调注册器、不写 store", () => {
    const tid = use("th_ins_empty");
    let calls = 0;
    const unsub = registerTailInsert(tid, () => {
      calls += 1;
      return true;
    });
    insertIntoThread(tid, "");
    unsub();
    insertIntoThread(tid, "");
    expect(calls).toBe(0);
    expect(tailDrafts.load(tid)).toBeUndefined();
  });
});
