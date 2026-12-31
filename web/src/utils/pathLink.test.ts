import { describe, expect, test } from "bun:test";
import { parseWorkspacePath, splitAtPathMentions, type AtPathPart } from "./pathLink";

// 缺陷锁定：早期规则把 `.html/.svg`（扩展名列表）、中文斜杠词（读/写）等误判成可点路径 chip；
// 现在只有整条由「.已知扩展名」拼成的扩展名列表与非 ASCII 文本不是 chip——点开头的隐藏路径
//（.github/workflows/ci.yml）照常识别（存在性由后端判定，不存在退回普通 code）。
// 目录路径（web/dist）仍识别为路径，打开时向后端 /path 解析为 dir/file/missing 再决定开目录浏览、开文件或提示不存在。
describe("parseWorkspacePath 保守判定", () => {
  test("拒绝扩展名列表/中文斜杠词/URL/系统路径", () => {
    expect(parseWorkspacePath(".html/.svg")).toBeNull();
    expect(parseWorkspacePath(".js/.ts")).toBeNull();
    expect(parseWorkspacePath(".gitignore")).toBeNull();
    expect(parseWorkspacePath(".")).toBeNull();
    expect(parseWorkspacePath("./internal/x.go")).toBeNull();
    expect(parseWorkspacePath("读/写")).toBeNull();
    expect(parseWorkspacePath("go test ./...")).toBeNull();
    expect(parseWorkspacePath("https://example.com/a.go")).toBeNull();
    expect(parseWorkspacePath("/etc/passwd")).toBeNull();
    expect(parseWorkspacePath("/usr/local/bin/tool")).toBeNull();
    expect(parseWorkspacePath("~/notes/a.md")).toBeNull();
    expect(parseWorkspacePath("a/../b.go")).toBeNull();
    expect(parseWorkspacePath("/Users/me/../etc/passwd")).toBeNull();
    expect(parseWorkspacePath("plainword")).toBeNull();
  });

  test("识别家目录与临时目录下的绝对路径与可选行号", () => {
    expect(parseWorkspacePath("/Users/me/notes/a.md")).toEqual({ path: "/Users/me/notes/a.md", line: undefined });
    expect(parseWorkspacePath("/home/me/app/main.go:42")).toEqual({ path: "/home/me/app/main.go", line: 42 });
    expect(parseWorkspacePath("/tmp/out.txt")).toEqual({ path: "/tmp/out.txt", line: undefined });
    expect(parseWorkspacePath("/tmp")).toEqual({ path: "/tmp", line: undefined });
    expect(parseWorkspacePath("/private/tmp/a.go:10-12")).toEqual({ path: "/private/tmp/a.go", line: 10, endLine: 12 });
    expect(parseWorkspacePath("/Users/me/.config/secret.toml")).toEqual({
      path: "/Users/me/.config/secret.toml",
      line: undefined,
    });
  });

  test("识别工作区相对路径与可选行号", () => {
    expect(parseWorkspacePath("web/dist")).toEqual({ path: "web/dist", line: undefined });
    expect(parseWorkspacePath(".github/workflows/ci.yml")).toEqual({ path: ".github/workflows/ci.yml", line: undefined });
    expect(parseWorkspacePath(".github/workflows/ci.yml:12-14")).toEqual({
      path: ".github/workflows/ci.yml",
      line: 12,
      endLine: 14,
    });
    expect(parseWorkspacePath(".husky/pre-push")).toEqual({ path: ".husky/pre-push", line: undefined });
    expect(parseWorkspacePath("internal/transport/http.go:42")).toEqual({ path: "internal/transport/http.go", line: 42 });
    expect(parseWorkspacePath("README.md")).toEqual({ path: "README.md", line: undefined });
  });

  test("支持行号范围 start-end，拒绝倒序/非法范围", () => {
    expect(parseWorkspacePath("go_server/internal/http/user_billing.go:595-612")).toEqual({
      path: "go_server/internal/http/user_billing.go",
      line: 595,
      endLine: 612,
    });
    expect(parseWorkspacePath("internal/x.go:10-5")).toBeNull();
    expect(parseWorkspacePath("internal/x.go:0-5")).toBeNull();
    expect(parseWorkspacePath("internal/x.go:5-")).toBeNull();
  });
});

describe("splitAtPathMentions", () => {
  test("@path 提及命中且不误伤邮箱", () => {
    const parts = splitAtPathMentions("看 @internal/x.go:7 和 user@example.com");
    const chips = parts.filter((p): p is Extract<AtPathPart, { t: "path" }> => p.t === "path");
    expect(chips).toHaveLength(1);
    expect(chips[0].link).toEqual({ path: "internal/x.go", line: 7 });
  });
});
