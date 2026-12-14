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
