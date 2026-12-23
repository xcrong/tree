import type { CommandInfo } from "../types";

// 斜杠补全的纯逻辑层：不碰 React/ProseMirror，只把「已输入的 query + 命令表」
// 算成菜单项与替换范围，供 @tiptap/suggestion 的 items/command 回调调用，
// 也让过滤规则可脱离编辑器单测（bun test）。
export interface SlashItem {
  name: string;
  description: string;
  mode: "top" | "compact";
  /** 已输入的匹配段：top 模式为命令名查询，compact 模式为 /compact 后的参数段。 */
  arg: string;
  label: string;
  insert: string;
}

// /compact 二级：空参等价 local（默认本地归档，无 LLM），snapshot 为兼容别名，soft 走 LLM 摘要。
export const COMPACT_SUBCOMMANDS: { name: string; description: string }[] = [
  { name: "snapshot", description: "默认本地归档（无 LLM），空参同义" },
  { name: "local", description: "本地归档（无 LLM，同 snapshot）" },
  { name: "soft", description: "走 LLM 摘要" },
];

const COMPACT_QUERY_RE = /^compact\s+(\S*)$/i;
const TOP_QUERY_RE = /^[A-Za-z0-9_-]*$/;

export function resolveSlashItems(cmds: CommandInfo[], query: string): SlashItem[] {
  const compact = COMPACT_QUERY_RE.exec(query);
  if (compact) {
    const arg = compact[1] ?? "";
    const prefix = arg.toLowerCase();
    return COMPACT_SUBCOMMANDS.filter((c) => c.name.toLowerCase().startsWith(prefix))
      .map((c) => ({
        name: c.name,
        description: c.description,
        mode: "compact" as const,
        arg,
        label: `/compact ${c.name}`,
        insert: c.name,
      }))
      .slice(0, 8);
  }
  // 顶层只认命令名字符：含 /、空格、冒号或中文的 query 直接早退，
  // 免得 https:// 这类 URL 在光标处误弹菜单（插件只负责找到 /，真伪由这里定）。
  if (!TOP_QUERY_RE.test(query)) return [];
  const prefix = query.toLowerCase();
  const list = prefix === "" ? cmds : cmds.filter((c) => c.name.toLowerCase().startsWith(prefix));
  return list
    .map((c) => ({
      name: c.name,
      description: c.description ?? "",
      mode: "top" as const,
      arg: "",
      label: `/${c.name}`,
      insert: `/${c.name}`,
    }))
    .slice(0, 8);
}

export function sliceSlashRange(
  range: { from: number; to: number },
  item: SlashItem,
): { from: number; to: number } {
  if (item.mode === "top") return { from: range.from, to: range.to };
  // compact 的 range 覆盖整个 "/compact <arg>"，只替换参数段，保住用户打出的 /compact 头与大小写。
  return { from: range.to - item.arg.length, to: range.to };
}
