// 文件路径 → Shiki 语言名（id/别名）：工具结果里的代码正文（edit diff / read / write 输出）没有
// 围栏的 `language-*` 标记，语言只能从工具操作的文件路径推。
// 只映射随包内置的语法（codeHighlight.ts 的 BUNDLED_LANGUAGES）：读文件/改文件是高频普通动作，
// 不该被动触发 CDN 拉语法；表外后缀一律留白（纯文本），与围栏块「拿不到语法就留白」同口径。
// 改 BUNDLED_LANGUAGES 时同步这两张表。

const EXT_LANGUAGES = new Map<string, string>([
  ["ts", "typescript"],
  ["mts", "typescript"],
  ["cts", "typescript"],
  ["tsx", "tsx"],
  ["js", "javascript"],
  ["mjs", "javascript"],
  ["cjs", "javascript"],
  ["jsx", "jsx"],
  ["json", "json"],
  ["jsonc", "jsonc"],
  ["json5", "json5"],
  ["html", "html"],
  ["htm", "html"],
  ["css", "css"],
  ["scss", "scss"],
  ["md", "markdown"],
  ["markdown", "markdown"],
  ["yaml", "yaml"],
  ["yml", "yaml"],
  ["toml", "toml"],
  ["ini", "ini"],
  ["diff", "diff"],
  ["patch", "diff"],
  ["mk", "makefile"],
  ["dockerfile", "dockerfile"],
  ["sh", "bash"],
  ["bash", "bash"],
  ["zsh", "zsh"],
  ["py", "python"],
  ["go", "go"],
  ["rs", "rust"],
  ["java", "java"],
  ["kt", "kotlin"],
  ["kts", "kotlin"],
  ["swift", "swift"],
  ["c", "c"],
  // .h 语言归属靠猜（C/C++），按 c 着色总比留白可读。
  ["h", "c"],
  ["cs", "csharp"],
  ["php", "php"],
  ["lua", "lua"],
  ["sql", "sql"],
  ["xml", "xml"],
  ["svg", "xml"],
  ["vue", "vue"],
  ["svelte", "svelte"],
  ["graphql", "graphql"],
  ["gql", "graphql"],
  ["proto", "protobuf"],
  ["ps1", "powershell"],
  ["psm1", "powershell"],
  ["psd1", "powershell"],
  ["nix", "nix"],
  ["zig", "zig"],
]);

// 无后缀或点开头的文件名按整名判（extname 取不到这些）。
const FILE_LANGUAGES = new Map<string, string>([
  ["dockerfile", "dockerfile"],
  ["makefile", "makefile"],
  ["gnumakefile", "makefile"],
  [".bashrc", "bash"],
  [".bash_profile", "bash"],
  [".profile", "bash"],
  [".zshrc", "zsh"],
]);

/** 按路径最后一段的后缀（或整名）判语言；不区分大小写，Windows 反斜杠同吃，推不出返回 undefined。 */
export function languageOfPath(path: string | undefined): string | undefined {
  const base = (path ?? "").trim().split(/[\\/]/).pop() ?? "";
  const lower = base.toLowerCase();
  const byName = FILE_LANGUAGES.get(lower);
  if (byName !== undefined) return byName;
  const dot = lower.lastIndexOf(".");
  // dot === 0 是点开头的整名（查过表了），落在末尾是没有后缀。
  if (dot <= 0 || dot === lower.length - 1) return undefined;
  return EXT_LANGUAGES.get(lower.slice(dot + 1));
}
