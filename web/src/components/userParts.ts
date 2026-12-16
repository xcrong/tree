// user 文本围栏切分（纯逻辑）：历史侧渲染直出代码块、尾输入框召回时还原成
// 段落+代码块节点共用同一份口径，免得两边对围栏闭合的理解漂移。

export function splitParas(text: string): string[] {
  return text
    .split(/\n{2,}/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// user 文本分片：围栏代码块单独直出，其余仍按段走引用块（保持纯文本口径，不渲染 markdown）。
// 围栏认 ``` 起头行（语言标注可选），闭合按 CommonMark 口径：整行只有反引号且个数 ≥ 开启围栏。
// 闭合必须比长短——若只认「正好 3 个」，内容里一行 ``` 会把 ```` 围栏提前闭合，后半段裸奔成正文。
export type UserPart = { t: "text"; text: string } | { t: "code"; text: string };

export function backtickRun(line: string): number {
  const trimmed = line.trim();
  const run = /^`+/.exec(trimmed)?.[0].length ?? 0;
  return run === trimmed.length ? run : 0;
}

export function splitUserParts(text: string): UserPart[] {
  const lines = text.split("\n");
  const parts: UserPart[] = [];
  let buf: string[] = [];
  let code: string[] | null = null;
  let fenceLen = 0;
  const flushText = () => {
    const t = buf.join("\n");
    buf = [];
    for (const p of splitParas(t)) parts.push({ t: "text", text: p });
  };
  const flushCode = () => {
    if (code) {
      const t = code.join("\n");
      if (t.trim()) parts.push({ t: "code", text: t });
    }
    code = null;
    fenceLen = 0;
  };
  for (const line of lines) {
    if (code) {
      if (backtickRun(line) >= fenceLen) flushCode();
      else code.push(line);
      continue;
    }
    const head = line.trimStart();
    if (head.startsWith("```")) {
      flushText();
      code = [];
      fenceLen = /^`+/.exec(head)?.[0].length ?? 3;
      continue;
    }
    buf.push(line);
  }
  if (code) flushCode();
  else flushText();
  return parts;
}
