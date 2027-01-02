import { describe, expect, test } from "bun:test";
import { editDiffCode, parseEditDiff, toolDescription, toolFullArgsText, toolHeaderPreview, writeContent, type ToolItem } from "./toolrun";

const item = (p: Partial<ToolItem>): ToolItem => ({ name: "read", args: "{}", output: "", isErr: false, ...p });
const j = (v: Record<string, unknown>) => JSON.stringify(v);

const editDiff = [
  "Successfully replaced 1 block(s) in a.go.",
  "Diff:",
  " 1 ctx",
  "-2 old line",
  "+2 new line",
  "   ...",
  "Patch:",
  "--- a.go",
  "+++ a.go",
  "@@ -1,2 +1,2 @@",
  " ctx",
  "-old line",
  "+new line",
  "First changed line: 2",
].join("\n");

// 头部摘要 + 展开全量口径：不贴原始 JSON，只显主键；全量仅头部未显全且 output 未含时补。
describe("toolHeaderPreview / toolFullArgsText", () => {
  test("edit：头显路径；成功（有 diff）不贴全 JSON，失败贴全 args 排查", () => {
    const ok = item({ name: "edit", args: j({ path: "a.go", edits: [{ oldText: "old line", newText: "new line" }] }), output: editDiff });
    expect(toolHeaderPreview(ok)).toBe("a.go");
    expect(toolFullArgsText(ok)).toBeNull();

    const bad = item({ name: "edit", args: j({ path: "a.go", edits: [{ oldText: "nope", newText: "x" }] }), output: "Could not find the exact text in a.go. The old text must match exactly including all whitespace and newlines.", isErr: true });
    expect(toolHeaderPreview(bad)).toBe("a.go");
    expect(toolFullArgsText(bad)).toBe(bad.args);

    const streaming = item({ name: "edit", args: '{"path":"a.go","edi', output: editDiff });
    expect(toolHeaderPreview(streaming)).toBe("a.go");
  });

  test("parseEditDiff：只取 Diff 段，按行号前缀映射 add/del/ctx/hunk", () => {
    expect(parseEditDiff(editDiff)).toEqual([
      { kind: "head", text: "Successfully replaced 1 block(s) in a.go." },
      { kind: "ctx", text: "ctx" },
      { kind: "del", text: "old line" },
      { kind: "add", text: "new line" },
      { kind: "hunk", text: "..." },
    ]);
    expect(parseEditDiff("Could not find the exact text in a.go.")).toBeNull();
  });

  test("editDiffCode：add/ctx 拼新侧、del/ctx 拼旧侧，at 与行对齐（ctx 取新侧）", () => {
    const rows = parseEditDiff(editDiff);
    expect(rows).not.toBeNull();
    expect(editDiffCode(rows ?? [])).toEqual({
      next: "ctx\nnew line",
      prev: "ctx\nold line",
      at: [null, { side: "next", line: 0 }, { side: "prev", line: 1 }, { side: "next", line: 1 }, null],
    });
  });

  test("read/ls：头显 path（read 带在场 offset/limit），展开不补", () => {
    expect(toolHeaderPreview(item({ args: j({ path: "a.txt" }) }))).toBe("a.txt");
    expect(toolFullArgsText(item({ args: j({ path: "a.txt" }) }))).toBeNull();
    expect(toolHeaderPreview(item({ args: j({ path: "a.txt", offset: 5, limit: 10 }) }))).toBe("a.txt offset=5 limit=10");
    expect(toolHeaderPreview(item({ name: "ls", args: j({ path: "src" }) }))).toBe("src");
    expect(toolHeaderPreview(item({ name: "ls", args: "{}" }))).toBe("");
  });

  test("grep：头显 pattern（带在场 path/limit），短 pattern 展开不补、长 pattern 补原文", () => {
    expect(toolHeaderPreview(item({ name: "grep", args: j({ pattern: "foo" }) }))).toBe("foo");
    expect(toolHeaderPreview(item({ name: "grep", args: j({ pattern: "foo", path: "src", limit: 10 }) }))).toBe("foo in src limit=10");
    expect(toolFullArgsText(item({ name: "grep", args: j({ pattern: "foo", path: "src" }) }))).toBeNull();
    const long = "x".repeat(90);
    expect(toolFullArgsText(item({ name: "grep", args: j({ pattern: long }) }))).toBe(long);
  });

  test("exec：头显命令原文（带 cwd），短命令展开不补，长/多行命令补原文", () => {
    expect(toolHeaderPreview(item({ name: "exec", args: j({ cmd: "go test ./..." }) }))).toBe("go test ./...");
    expect(toolHeaderPreview(item({ name: "exec", args: j({ cmd: "pwd", cwd: "sub" }) }))).toBe("pwd (in sub)");
    expect(toolFullArgsText(item({ name: "exec", args: j({ cmd: "echo hi" }) }))).toBeNull();
    const longCmd = `echo ${"x".repeat(90)}`;
    expect(toolFullArgsText(item({ name: "exec", args: j({ cmd: longCmd }) }))).toBe(longCmd);
    const multi = "echo a\necho b";
    expect(toolFullArgsText(item({ name: "exec", args: j({ cmd: multi }) }))).toBe(multi);
    // 模型串写的别名（code/command，后端归一执行）标题同样显命令，不留空白。
    expect(toolHeaderPreview(item({ name: "exec", args: j({ description: "读文件", code: "sed -n 1p a.go" }) }))).toBe(
      "读文件 · sed -n 1p a.go",
    );
    expect(toolHeaderPreview(item({ name: "exec", args: j({ command: "ls", workdir: "sub" }) }))).toBe("ls (in sub)");
  });

  test("write：头显 path；成功正文取 content 且不贴全 JSON，失败贴全 args", () => {
    const ok = item({ name: "write", args: j({ path: "b.txt", content: "line1\nline2" }), output: "Successfully wrote to b.txt" });
    expect(toolHeaderPreview(ok)).toBe("b.txt");
    expect(writeContent(ok)).toBe("line1\nline2");
    expect(toolFullArgsText(ok)).toBeNull();

    const bad = item({ name: "write", args: j({ path: "b.txt", content: "x" }), output: "越界", isErr: true });
    expect(writeContent(bad)).toBeNull();
    expect(toolFullArgsText(bad)).toBe(bad.args);
  });

  test("spawn 回退卡：头显 title（含 kind），task 未在头显全时展开补原文", () => {
    const withTitle = item({ name: "spawn", args: j({ title: "调查", kind: "explorer", task: "做 X" }) });
    expect(toolHeaderPreview(withTitle)).toBe("调查 (explorer)");
    expect(toolFullArgsText(withTitle)).toBe("做 X");
    const noTitle = item({ name: "spawn", args: j({ task: "做 X" }) });
    expect(toolHeaderPreview(noTitle)).toBe("做 X");
    expect(toolFullArgsText(noTitle)).toBeNull();
  });

  test("未知工具/半截 args：回退原始截断文本与全量", () => {
    const unknown = item({ name: "mystery", args: j({ q: "x".repeat(90) }) });
    expect(toolHeaderPreview(unknown)).toBe(unknown.args.slice(0, 80));
    expect(toolFullArgsText(unknown)).toBe(unknown.args);
    const short = item({ name: "mystery", args: j({ q: "x" }) });
    expect(toolFullArgsText(short)).toBeNull();
  });
});

describe("description 人话优先", () => {
  test("头部 description 在前、主键细节在后；无 description 回旧口径", () => {
    const withDesc = item({ name: "exec", args: j({ description: "跑测试，期望全绿", cmd: "go test ./..." }) });
    expect(toolDescription(withDesc)).toBe("跑测试，期望全绿");
    expect(toolHeaderPreview(withDesc)).toBe("跑测试，期望全绿 · go test ./...");
    const legacy = item({ name: "exec", args: j({ cmd: "go test ./..." }) });
    expect(toolDescription(legacy)).toBe("");
    expect(toolHeaderPreview(legacy)).toBe("go test ./...");
  });

  test("edit/write 带 description：标题描述在前、路径在后", () => {
    const edit = item({ name: "edit", args: j({ description: "补限额校验", path: "/repo/spawn.go", edits: [{ oldText: "a", newText: "b" }] }) });
    expect(toolHeaderPreview(edit)).toBe("补限额校验 · /repo/spawn.go");
    const write = item({ name: "write", args: j({ description: "写限额测试", path: "/repo/limit_test.go", content: "x" }) });
    expect(toolHeaderPreview(write)).toBe("写限额测试 · /repo/limit_test.go");
  });

  test("codemode 带顶层 description：标题显描述而非代码片段", () => {
    const code = 'const r = await Promise.all([tools.exec({cmd:"ls scripts", description:"list scripts"})]);';
    const withTop = item({ name: "codemode", args: j({ description: "审计工程卫生", code }) });
    expect(toolDescription(withTop)).toBe("审计工程卫生");
    expect(toolHeaderPreview(withTop).startsWith("审计工程卫生 · ")).toBe(true);
    expect(toolHeaderPreview(withTop)).not.toContain("const r");
  });

  test("codemode 顶层漏写：回退第一个嵌套 description", () => {
    const code = 'const r = await Promise.all([tools.exec({cmd:"ls -la scripts", description:"list scripts and workflows"}), tools.read({path:"AGENTS.md", description:"read AGENTS.md"})]);';
    const noTop = item({ name: "codemode", args: j({ code }) });
    expect(toolDescription(noTop)).toBe("list scripts and workflows");
    expect(toolHeaderPreview(noTop).startsWith("list scripts and workflows · ")).toBe(true);
    const bare = item({ name: "codemode", args: j({ code: "const x = 1;" }) });
    expect(toolDescription(bare)).toBe("");
  });
});
