// done one-line hint: extract "Sub-session {id} ({name}) completed/failed" (or the legacy
// Chinese "子会话 {id}（{name}）已完成/已失败") from the full wake text; fall back to a
// 60-char truncation when nothing matches.
export function parseDoneLabel(text: string): { label: string; ok: boolean | null; id: string } {
  const m = text.match(/子会话\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*已(完成|失败)/);
  if (m) return { label: `子会话 ${m[1]}（${m[2]}）已${m[3]}`, ok: m[3] === "完成", id: m[1] };
  const me = text.match(/Sub-session\s*(\S+?)\s*[（(]\s*(.*?)\s*[）)]\s*(completed|failed)/i);
  if (me) {
    const done = me[3].toLowerCase() === "completed";
    return { label: `Sub-session ${me[1]} (${me[2]}) ${done ? "completed" : "failed"}`, ok: done, id: me[1] };
  }
  const first = (text.split("\n")[0] ?? "").replace(/\s+/g, " ").trim() || text.replace(/\s+/g, " ").trim();
  const runes = [...first];
  const label = runes.length > 60 ? runes.slice(0, 60).join("") + "…" : first;
  const ok = /已失败|failed/i.test(text) ? false : /已完成|completed/i.test(text) ? true : null;
  return { label, ok, id: "" };
}
