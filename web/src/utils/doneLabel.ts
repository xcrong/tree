// done one-line hint: extract "SubThread {id} ({title}) completed/failed/interrupted" from the
// full wake text; fall back to a 60-char truncation when nothing matches.
// 状态判定只认首行：正文（如 Super 派发 Thread 成功回执里完整的 <threadSummary>）提到
// failed/completed/SubThread 字样都只是内容，不得左右标签、id 与徽标颜色。
export function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const first = (text.split("\n")[0] ?? "").trim();
  // Super 派发 Thread 的三类回执（internal/engine/supertree_store.go notifySuperThread*）：
  // 首行 `[Thread completed|failed|needs user] <id> (<title>) finished with status succeeded|ended in failure|is waiting on a user decision…`。
  // 标题贪婪到最后一个右括号：failed 回执行内还带载荷（失败原因），要保住整段标题。
  const tc = first.match(
    /^\[Thread\s+(completed|failed|needs\s+user)\]\s+(\S+?)\s*[（(]\s*(.*)\s*[）)]\s+(?:finished with status succeeded|ended in failure|is waiting on a user decision)/i,
  );
  if (tc) {
    const state = tc[1].toLowerCase().replace(/\s+/g, " ");
    const ok = state === "completed" ? true : state === "failed" ? false : null;
    return { label: `Thread ${tc[2]} (${tc[3]}) ${state}`, ok, id: tc[2] };
  }
  // 锚定行首且只看首行、贪婪到最后一个状态词：cmd 里出现 ") completed" 或正文提到 Background exec 都不误判。
  const bg = first.match(/^Background\s+exec\s+(\S+)\s*[（(].*[）)]\s*(completed|failed)/i);
  if (bg) {
    const done = bg[2].toLowerCase() === "completed";
    return { label: `Background exec ${bg[1]} ${done ? "completed" : "failed"}`, ok: done, id: bg[1] };
  }
  // sub_btw 侧问：首行固定 SubThread {id} ({title}) side answer[ failed]，锚定整首行匹配。
  // 成功给中性 ok=null（同 interrupted）：侧问答案只是数据，不能让正文里的 failed/completed 误判颜色。
  const side = first.match(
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
  const me = first.match(/SubThread\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*(completed|failed|interrupted)/i);
  if (me) {
    const state = me[3].toLowerCase();
    // interrupted 是父 Thread 主动叫停：既非成功也非失败，ok=null 中性展示。
    const ok = state === "completed" ? true : state === "failed" ? false : null;
    return { label: `SubThread ${me[1]} (${me[2]}) ${state}`, ok, id: me[1] };
  }
  const flat = first.replace(/\s+/g, " ").trim();
  const runes = [...flat];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : flat;
  const ok = /failed/i.test(first) ? false : /completed/i.test(first) ? true : null;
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
  // Super 派发 Thread 成功回执：完整 summary 包在 <threadSummary> 里，只抽它。
  // 闭合标签后须接模板尾句（The threadSummary above is…，旧格式 Read it with tree_read…）或文本终尾才算真闭合，防 summary 字面提到闭合标签时假闭合。
  const ts = text.match(
    /<threadSummary[^>]*>([\s\S]*?)<\/threadSummary>(?=\s*(?:The threadSummary above is|Read it with tree_read)|\s*$)/i,
  );
  if (ts) return (ts[1] ?? "").trim();
  // 闭合标签后须接 wake 模板句或文本终尾才算真正闭合：正文里字面提到 </subThreadResult> 时，
  // 靠这道 lookahead 跳过假闭合、续读到真闭合（非贪婪匹配会自行扩张）。
  const m = text.match(
    /<subThreadResult[^>]*>([\s\S]*?)<\/subThreadResult>(?=\s*The SubThread\s+(?:has completed|task failed|was stopped)|\s*$)/i,
  );
  if (m) return (m[1] ?? "").trim();
  const lines = text.split("\n");
  const head = (lines[0] ?? "").trim();
  // Super 派发 Thread 回执的无标签回退：成功回执首行只是状态头，整行剥掉；
  // failed / needs user 的行内载荷（失败原因 / 待答问题）就是用户要展开读的正文，抽出来留在首位。
  const th = head.match(
    /^\[Thread\s+(completed|failed|needs\s+user)\]\s+\S+\s*[（(]\s*(.*)\s*[）)]\s+(?:finished with status succeeded[.:]?|ended in failure:\s*|is waiting on a user decision:\s*)(.*)$/i,
  );
  let rest: string[];
  if (th) {
    rest = lines.slice(1);
    const payload = (th[3] ?? "").trim();
    if (payload) rest = [payload, ...rest];
  } else {
    // 状态头容忍尾随标点（如 `completed.`）：剥头正则放行非字词尾随符。
    rest = /^SubThread\s+\S+.*\b(completed|failed|interrupted)[^\w\s]*\s*$/i.test(head) ? lines.slice(1) : lines;
  }
  // 模板句只削尾段：正文中间以同类句开头的行是正文内容，不可整行误删。
  while (
    rest.length > 0 &&
    /^\s*(The SubThread has completed|The SubThread task failed|The SubThread was stopped|The threadSummary above is\b|Read it with tree_read\b|The user answers on that Thread's card\b)/.test(
      rest[rest.length - 1] ?? "",
    )
  ) {
    rest.pop();
  }
  return rest.join("\n").trim();
}
