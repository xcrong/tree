// done one-line hint: extract "SubThread {id} ({title}) completed/failed/interrupted" from the
// full wake text; fall back to a 60-char truncation when nothing matches.
export function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  // 锚定行首且只看首行、贪婪到最后一个状态词：cmd 里出现 ") completed" 或正文提到 Background exec 都不误判。
  const bg = (text.split("\n")[0] ?? "").match(/^Background\s+exec\s+(\S+)\s*[（(].*[）)]\s*(completed|failed)/i);
  if (bg) {
    const done = bg[2].toLowerCase() === "completed";
    return { label: `Background exec ${bg[1]} ${done ? "completed" : "failed"}`, ok: done, id: bg[1] };
  }
  // sub_btw 侧问：首行固定 SubThread {id} ({title}) side answer[ failed]，锚定整首行匹配。
  // 成功给中性 ok=null（同 interrupted）：侧问答案只是数据，不能让正文里的 failed/completed 误判颜色。
  const side = (text.split("\n")[0] ?? "").match(
    /^SubThread\s+(\S+)\s*[（(]\s*(.*?)\s*[）)]\s+side answer(\s+failed)?\s*$/i,
  );
  if (side) {
    const failed = Boolean(side[3]);
    return {
      label: `SubThread ${side[1]} (${side[2]}) side answer${failed ? " failed" : ""}`,
      ok: failed ? false : null,
      id: side[1],
    };
  }
  const me = text.match(/SubThread\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*(completed|failed|interrupted)/i);
  if (me) {
    const state = me[3].toLowerCase();
    // interrupted 是父 Thread 主动叫停：既非成功也非失败，ok=null 中性展示。
    const ok = state === "completed" ? true : state === "failed" ? false : null;
    return { label: `SubThread ${me[1]} (${me[2]}) ${state}`, ok, id: me[1] };
  }
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : first;
  const ok = /failed/i.test(text) ? false : /completed/i.test(text) ? true : null;
  return { label, ok, id: "" };
}

// done 展开正文：只抽 <subThreadResult> 包裹的回报本体，剥掉给 provider 的 wake 模板
//（首行状态头 + 尾部「Verify its artifacts…」指令句），否则用户展开读到的全是模板噪音。
// 无标签正文回退：去首行状态头、剔尾部模板句。
export function parseDoneBody(text: string): string {
  const bgm = text.match(
    /<backgroundExecResult[^>]*>([\s\S]*?)<\/backgroundExecResult>(?=\s*(?:Full output log:|Check the artifacts)|\s*$)/i,
  );
  if (bgm) return (bgm[1] ?? "").trim();
  // sub_btw 侧问答案：先剥 <subThreadSideResult> 外壳只留答案正文（首行状态头与尾部说明不展开给用户）。
  // 闭合标签后必须接模板尾句（成功）、原因行（失败）或文本终尾才算真闭合，防正文里字面提到闭合标签时假闭合。
  const side = text.match(
    /<subThreadSideResult[^>]*>([\s\S]*?)<\/subThreadSideResult>(?=\s*(?:This is a read-only|Side question|$))/i,
  );
  if (side) return (side[1] ?? "").trim();
  // 闭合标签后须接 wake 模板句或文本终尾才算真正闭合：正文里字面提到 </subThreadResult> 时，
  // 靠这道 lookahead 跳过假闭合、续读到真闭合（非贪婪匹配会自行扩张）。
  const m = text.match(
    /<subThreadResult[^>]*>([\s\S]*?)<\/subThreadResult>(?=\s*The SubThread\s+(?:has completed|task failed|was stopped)|\s*$)/i,
  );
  if (m) return (m[1] ?? "").trim();
  const lines = text.split("\n");
  const head = (lines[0] ?? "").trim();
  // 状态头容忍尾随标点（如 `completed.`）：剥头正则放行非字词尾随符。
  const rest = /^SubThread\s+\S+.*\b(completed|failed|interrupted)[^\w\s]*\s*$/i.test(head) ? lines.slice(1) : lines;
  // 模板句只削尾段：正文中间以同类句开头的行是正文内容，不可整行误删。
  while (
    rest.length > 0 &&
    /^\s*(The SubThread has completed|The SubThread task failed|The SubThread was stopped)\b/.test(rest[rest.length - 1] ?? "")
  ) {
    rest.pop();
  }
  return rest.join("\n").trim();
}
