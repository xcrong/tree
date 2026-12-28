import { describe, expect, test } from "bun:test";
import { languageOfPath } from "./codeLanguage";

describe("languageOfPath", () => {
  test("按后缀推内置语言名，大小写不敏感", () => {
    expect(languageOfPath("internal/tools/edit.go")).toBe("go");
    expect(languageOfPath("web/src/App.TSX")).toBe("tsx");
    expect(languageOfPath("a/b/c.mjs")).toBe("javascript");
    expect(languageOfPath("notes/README.md")).toBe("markdown");
    expect(languageOfPath("deploy/Dockerfile")).toBe("dockerfile");
    expect(languageOfPath("dir/x.dockerfile")).toBe("dockerfile");
    expect(languageOfPath("scratch/.zshrc")).toBe("zsh");
  });

  test("Windows 反斜杠路径同吃", () => {
    expect(languageOfPath("web\\src\\main.ts")).toBe("typescript");
    expect(languageOfPath("C:\\repo\\Makefile")).toBe("makefile");
  });

  test("推不出就是 undefined（表外后缀、无后缀、点开头整名、空输入）", () => {
    expect(languageOfPath("notes.txt")).toBeUndefined();
    expect(languageOfPath("README")).toBeUndefined();
    expect(languageOfPath(".env")).toBeUndefined();
    expect(languageOfPath("a.")).toBeUndefined();
    expect(languageOfPath("")).toBeUndefined();
    expect(languageOfPath(undefined)).toBeUndefined();
  });
});
