// done one-line hint: extract "SubThread {id} ({title}) completed/failed" from the
// full wake text; fall back to a 60-char truncation when nothing matches.
export function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const me = text.match(/SubThread\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*(completed|failed)/i);
  if (me) {
    const done = me[3].toLowerCase() === "completed";
    return { label: `SubThread ${me[1]} (${me[2]}) ${done ? "completed" : "failed"}`, ok: done, id: me[1] };
  }
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : first;
  const ok = /failed/i.test(text) ? false : /completed/i.test(text) ? true : null;
  return { label, ok, id: "" };
}

// done 展开正文：只抽 <subThreadResult> 包裹的回报本体，剥掉给 provider 的 wake 模板
//（首行状态头 + 尾部「Verify its artifacts…」指令句），否则用户展开读到的全是模板噪音。
// 无标签的老数据回退：去首行状态头、剔尾部模板句。
export function parseDoneBody(text: string): string {
  // 闭合标签后须接 wake 模板句或文本终尾才算真正闭合：正文里字面提到 </subThreadResult> 时，
  // 靠这道 lookahead 跳过假闭合、续读到真闭合（非贪婪匹配会自行扩张）。
  const m = text.match(
    /<subThreadResult[^>]*>([\s\S]*?)<\/subThreadResult>(?=\s*The SubThread\s+(?:has completed|task failed)|\s*$)/i,
  );
  if (m) return (m[1] ?? "").trim();
  const lines = text.split("\n");
  const head = (lines[0] ?? "").trim();
  // 状态头容忍尾随标点（老数据 `completed.`）：剥头正则放行非字词尾随符。
  const rest = /^SubThread\s+\S+.*\b(completed|failed)[^\w\s]*\s*$/i.test(head) ? lines.slice(1) : lines;
  // 模板句只削尾段：正文中间以同类句开头的行是正文内容，不可整行误删。
  while (
    rest.length > 0 &&
    /^\s*(The SubThread has completed|The SubThread task failed)\b/.test(rest[rest.length - 1] ?? "")
  ) {
    rest.pop();
  }
  return rest.join("\n").trim();
}
