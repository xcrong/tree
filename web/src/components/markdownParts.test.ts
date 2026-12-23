import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoMarkdown } from "./markdownParts";

function render(source: string): string {
  return renderToStaticMarkup(React.createElement(MemoMarkdown, { source }));
}

describe("CJK 紧邻强调", () => {
  test("标点收尾的粗体前缀紧邻中文正文：拆成 strong + 普通文本", () => {
    expect(render("**验证：**前端 lint")).toBe("<p><strong>验证：</strong>前端 lint</p>");
    expect(render("**验证：**和构建")).toBe("<p><strong>验证：</strong>和构建</p>");
  });

  test("英文强调与常规中文紧邻强调不回归", () => {
    expect(render("**Inspecting frontend rendering paths**")).toBe(
      "<p><strong>Inspecting frontend rendering paths</strong></p>",
    );
    expect(render("中文 **粗体**紧邻文本")).toBe("<p>中文 <strong>粗体</strong>紧邻文本</p>");
  });

  test("围栏与行内代码里的星号保持原文", () => {
    const fenced = render("```\n**验证：**前端 lint\n```");
    expect(fenced).toContain("<code>**验证：**前端 lint\n</code>");
    expect(fenced).not.toContain("<strong>");
    expect(render("`**验证：**前端 lint`")).toContain("<code>**验证：**前端 lint</code>");
  });
});
