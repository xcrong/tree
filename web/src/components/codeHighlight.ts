// 代码高亮：Shiki 4（MIT）按需懒加载，配色全走 CSS 变量（--tree-code-*，见 styles/tokens.css），
// 一套主题同时管浅/深色——切 html[data-theme] 只换变量值，不重跑 tokenize。
// 做法对齐 ../pi/apps/roam/src/web/engines.ts 与 elanor-code-themes/shiki：
// - shiki/core + shiki/engine/javascript（JS 正则引擎，不依赖 wasm，页面 CSP 不开 wasm-unsafe-eval 也能跑）；
//   语法是纯数据模块，每个语言各自成 chunk，首次用到才下载。
// - 只内置常用语言（BUNDLED_LANGUAGES）省二进制；其余语言运行时从 CDN 按需取（见 CDN_LANGS）。
// - 流式尾块每帧都在长：保留最近 8 块的颜色 + grammarState，新代码若是旧代码按行续写，只 tokenize 新增行。
// - 超过 1000 字符的行不 tokenize（压缩后的单行会让正则回溯卡住页面），原样留白。

import type { GrammarState, HighlighterCore, LanguageRegistration, ThemeRegistration } from "shiki";

/** 一个 token：原文 + 颜色表达式（`var(--tree-code-*)`；未命中 scope 时为 undefined，继承正文色）。 */
export type HighlightToken = { readonly text: string; readonly color: string | undefined };
/** 一行 token；各行拼回（用 `\n`）即原文。 */
export type HighlightLine = readonly HighlightToken[];

const THEME_NAME = "tree";
/** 单行超过此长度不 tokenize（Shiki 会把它作为单个无色的 token 返回）。 */
const MAX_LINE_LENGTH = 1000;
/** 整块超过此字符数直接留白：几千行会生成上万个 span，且首帧同步着色会卡住页面。 */
const MAX_CODE_CHARS = 100_000;
/** 增量续写的缓存块数（同时流式的代码块很少）。 */
const KEPT_RECENT = 8;
/** 编译后正则的 LRU 容量：见 PatternCache。 */
const PATTERNS_KEPT = 1024;

/** 未命中语法角色时 Shiki 回落到主题 fg（即正文色）；渲染层不包 span、直接出文本。 */
export const CODE_PLAIN_COLOR = "var(--tree-text-primary)";

// 语义角色（comment / punctuation / keyword / function / variable / string / number / type）
// 与 scope 分组照搬 ../pi 的 elanor code 主题——那套分组已在 Shiki 4 的 TextMate 语法上验证过；
// 颜色全部是 CSS 变量，浅/深在 tokens.css 各定一套。
const CODE_THEME: ThemeRegistration = {
  name: THEME_NAME,
  // 颜色是 CSS 变量，浅深只由 tokens.css 的变量值决定，与 type 无关（同为 light 保证 Shiki 不做滤镜/替换）。
  type: "light",
  fg: CODE_PLAIN_COLOR,
  bg: "var(--tree-code-block-bg)",
  tokenColors: [
    {
      scope: ["comment", "punctuation.definition.comment", "string.comment"],
      settings: { foreground: "var(--tree-code-comment)" },
    },
    {
      scope: ["punctuation", "keyword.operator", "meta.brace", "punctuation.definition.tag", "punctuation.separator"],
      settings: { foreground: "var(--tree-code-punctuation)" },
    },
    {
      scope: ["keyword", "storage", "storage.type", "storage.modifier", "variable.language", "entity.name.tag"],
      settings: { foreground: "var(--tree-code-keyword)" },
    },
    {
      scope: ["entity.name.function", "support.function", "meta.function-call.generic"],
      settings: { foreground: "var(--tree-code-function)" },
    },
    {
      scope: [
        "variable",
        "variable.parameter",
        "variable.other",
        "meta.object-literal.key",
        "entity.other.attribute-name",
        "support.type.property-name",
        "entity.name.tag.yaml",
      ],
      settings: { foreground: "var(--tree-code-variable)" },
    },
    {
      scope: ["string", "string.regexp", "punctuation.definition.string", "punctuation.definition.template-expression"],
      settings: { foreground: "var(--tree-code-string)" },
    },
    {
      scope: ["constant.numeric", "constant.language", "constant.character.escape"],
      settings: { foreground: "var(--tree-code-number)" },
    },
    {
      scope: [
        "entity.name.type",
        "entity.name.class",
        "entity.name.namespace",
        "entity.other.inherited-class",
        "support.type",
        "support.class",
      ],
      settings: { foreground: "var(--tree-code-type)" },
    },
  ],
};

// 编译后的正则按 LRU 留最近 PATTERNS_KEPT 条：引擎默认的 Map 整页不淘汰，而代码里自造的模式
// （heredoc 结束符、原始字符串分隔符）每条约 3KB，长会话会把内存越推越高（../pi 实测 8000 条占 26MB）。
class PatternCache extends Map<string, RegExp | Error> {
  private readonly most: number;

  constructor(most: number) {
    super();
    this.most = most;
  }

  override get(pattern: string): RegExp | Error | undefined {
    const compiled = super.get(pattern);
    // 命中即移到队尾（最近使用）。
    if (compiled !== undefined) {
      super.delete(pattern);
      super.set(pattern, compiled);
    }
    return compiled;
  }

  override set(pattern: string, compiled: RegExp | Error): this {
    super.delete(pattern);
    super.set(pattern, compiled);
    for (const oldest of this.keys()) {
      if (this.size <= this.most) break;
      super.delete(oldest);
    }
    return this;
  }
}

type LoadedShiki = { readonly core: HighlighterCore };

let loading: Promise<LoadedShiki> | undefined;

function loadShiki(): Promise<LoadedShiki> {
  loading ??= Promise.all([import("shiki/core"), import("shiki/engine/javascript")])
    .then(async ([coreMod, engineMod]) => {
      const engine = engineMod.createJavaScriptRegexEngine({ cache: new PatternCache(PATTERNS_KEPT) });
      return { core: await coreMod.createHighlighterCore({ themes: [CODE_THEME], langs: [], engine }) };
    })
    .catch((error: unknown) => {
      // 加载失败清掉缓存 promise，下次用到再试（否则一次网络抖动会永久留白）。
      loading = undefined;
      throw error;
    });
  return loading;
}

type LanguageModule = { readonly default: LanguageRegistration[] };
type LanguageThunk = () => Promise<LanguageModule>;

// 随包内置的常用语言（37 个语法，共约 1.9MB）：名字写 id 或别名都行——shiki/langs/<name>.mjs
// 只是一层 re-export，同一个语法的多个名字共用一个 chunk，不额外占体积。
// 工具结果的路径→语言表（codeLanguage.ts）只映射这里内置的语言，增删语言时同步那张表。
// ruby 不内置：ruby.mjs 转手 import 了 cpp（768KB），会把这个大块拖进内置（改走 CDN 按需取）。
const BUNDLED_LANGUAGES = new Map<string, LanguageThunk>([
  ["typescript", () => import("shiki/langs/typescript.mjs")],
  ["ts", () => import("shiki/langs/ts.mjs")],
  ["mts", () => import("shiki/langs/mts.mjs")],
  ["cts", () => import("shiki/langs/cts.mjs")],
  ["tsx", () => import("shiki/langs/tsx.mjs")],
  ["javascript", () => import("shiki/langs/javascript.mjs")],
  ["js", () => import("shiki/langs/js.mjs")],
  ["jsx", () => import("shiki/langs/jsx.mjs")],
  ["json", () => import("shiki/langs/json.mjs")],
  ["jsonc", () => import("shiki/langs/jsonc.mjs")],
  ["json5", () => import("shiki/langs/json5.mjs")],
  ["html", () => import("shiki/langs/html.mjs")],
  ["css", () => import("shiki/langs/css.mjs")],
  ["scss", () => import("shiki/langs/scss.mjs")],
  ["markdown", () => import("shiki/langs/markdown.mjs")],
  ["md", () => import("shiki/langs/md.mjs")],
  ["yaml", () => import("shiki/langs/yaml.mjs")],
  ["yml", () => import("shiki/langs/yml.mjs")],
  ["toml", () => import("shiki/langs/toml.mjs")],
  ["ini", () => import("shiki/langs/ini.mjs")],
  ["diff", () => import("shiki/langs/diff.mjs")],
  ["docker", () => import("shiki/langs/docker.mjs")],
  ["dockerfile", () => import("shiki/langs/dockerfile.mjs")],
  ["make", () => import("shiki/langs/make.mjs")],
  ["makefile", () => import("shiki/langs/makefile.mjs")],
  ["shellscript", () => import("shiki/langs/shellscript.mjs")],
  ["sh", () => import("shiki/langs/sh.mjs")],
  ["bash", () => import("shiki/langs/bash.mjs")],
  ["shell", () => import("shiki/langs/shell.mjs")],
  ["zsh", () => import("shiki/langs/zsh.mjs")],
  ["python", () => import("shiki/langs/python.mjs")],
  ["py", () => import("shiki/langs/py.mjs")],
  ["go", () => import("shiki/langs/go.mjs")],
  ["rust", () => import("shiki/langs/rust.mjs")],
  ["rs", () => import("shiki/langs/rs.mjs")],
  ["java", () => import("shiki/langs/java.mjs")],
  ["kotlin", () => import("shiki/langs/kotlin.mjs")],
  ["kt", () => import("shiki/langs/kt.mjs")],
  ["swift", () => import("shiki/langs/swift.mjs")],
  ["c", () => import("shiki/langs/c.mjs")],
  ["csharp", () => import("shiki/langs/csharp.mjs")],
  ["cs", () => import("shiki/langs/cs.mjs")],
  ["php", () => import("shiki/langs/php.mjs")],
  ["lua", () => import("shiki/langs/lua.mjs")],
  ["sql", () => import("shiki/langs/sql.mjs")],
  ["xml", () => import("shiki/langs/xml.mjs")],
  ["vue", () => import("shiki/langs/vue.mjs")],
  ["svelte", () => import("shiki/langs/svelte.mjs")],
  ["graphql", () => import("shiki/langs/graphql.mjs")],
  ["gql", () => import("shiki/langs/gql.mjs")],
  ["proto", () => import("shiki/langs/proto.mjs")],
  ["protobuf", () => import("shiki/langs/protobuf.mjs")],
  ["powershell", () => import("shiki/langs/powershell.mjs")],
  ["nix", () => import("shiki/langs/nix.mjs")],
  ["zig", () => import("shiki/langs/zig.mjs")],
]);

// 未内置语言的 CDN 源（jsdelivr）。版本须与 package.json 的 shiki 一致：语法是纯数据模块，
// 和内置 core 版本对齐才不会解析出怪结果；升 shiki 时一并改这里。
const SHIKI_VERSION = "4.8.2";
const CDN_LANGS = `https://cdn.jsdelivr.net/npm/@shikijs/langs@${SHIKI_VERSION}/dist`;
// 只此形状的名字才拼进 URL：围栏乱写的 c++ / foo/bar 之类直接算没有，不去发请求。
const LANGUAGE_NAME = /^[a-z0-9][a-z0-9-]{0,47}$/;

/** 拿不到的语言：不再反复去撞 CDN（流式尾块每帧都会问一次）。 */
const unavailable = new Set<string>();
/** 已就绪的语言名（id 与别名）：命中即不再进加载流程。 */
const ready = new Set<string>();
/** 正在加载的语言：同一语言的多块代码共用一次请求。 */
const inflight = new Map<string, Promise<boolean>>();

async function loadLanguage(loaded: LoadedShiki, name: string): Promise<boolean> {
  const bundled = BUNDLED_LANGUAGES.get(name);
  let registrations: LanguageRegistration[];
  if (bundled !== undefined) {
    registrations = (await bundled()).default;
  } else {
    if (!LANGUAGE_NAME.test(name)) return false;
    // @vite-ignore：变量 URL 不进打包，运行时从 CDN 拉（jsdelivr 带 CORS *，可直接动态 import）。
    registrations = ((await import(/* @vite-ignore */ `${CDN_LANGS}/${name}.mjs`)) as LanguageModule).default;
  }
  await loaded.core.loadLanguage(registrations);
  // 注册后把 id 与别名都记成就绪：下面围栏再写 ts / typescript 任一个都走快路径。
  ready.add(name);
  for (const registration of registrations) {
    ready.add(registration.name);
    for (const alias of registration.aliases ?? []) ready.add(alias);
  }
  return true;
}

/** 确保 `name`（id 或别名）的语法已注册；内置无、CDN 也不行的返回 false（调用方留白）。 */
async function ensureLanguage(loaded: LoadedShiki, name: string): Promise<boolean> {
  if (ready.has(name)) return true;
  if (unavailable.has(name)) return false;
  let pending = inflight.get(name);
  if (pending === undefined) {
    pending = loadLanguage(loaded, name)
      .catch(() => false)
      .then((ok) => {
        if (!ok) unavailable.add(name);
        return ok;
      })
      .finally(() => {
        inflight.delete(name);
      });
    inflight.set(name, pending);
  }
  return pending;
}

/** 从 react-markdown 给围栏 code 的 className（`language-js`）取语言名，无语言返回 undefined。 */
export function languageOfClass(className: string | undefined): string | undefined {
  const match = /(?:^|\s)language-([^\s]+)/.exec(className ?? "");
  return match === null ? undefined : match[1].toLowerCase();
}

/** 一块已着色代码：供流式续写复用 grammarState 与已着色行。 */
type Recent = {
  readonly language: string;
  readonly code: string;
  readonly lines: readonly HighlightLine[];
  readonly grammar: unknown;
  readonly state: GrammarState | undefined;
};

const recent: Recent[] = [];

/**
 * 给 `code` 着色，`language` 是 Shiki 的语言 id 或别名（不区分大小写）。
 * 返回按行的 token；语言未收录、整块过大或加载失败时返回 null（调用方保持纯文本）。
 */
export async function highlightCode(code: string, language: string): Promise<readonly HighlightLine[] | null> {
  if (code.length > MAX_CODE_CHARS) return null;
  const name = language.toLowerCase();
  const loaded = await loadShiki();
  if (!(await ensureLanguage(loaded, name))) return null;
  const grammar = loaded.core.getLanguage(name);

  // 挑「本段代码从它按行续写而来」的最长已着色块：前缀相同且断点落在行首，才可复用语法状态。
  let before: Recent | undefined;
  for (const colored of recent) {
    if (colored.language !== name || colored.grammar !== grammar) continue;
    const goesOn =
      colored.code === code ||
      (colored.state !== undefined &&
        code.startsWith(colored.code) &&
        (colored.code.endsWith("\n") || code[colored.code.length] === "\n"));
    if (goesOn && colored.code.length >= (before?.code.length ?? -1)) before = colored;
  }
  if (before !== undefined && before.code === code) return before.lines;

  // 语法状态绑在语法对象上：后来 loadLanguage 触发了语法重建（嵌入语言加载会重建引用它的语法），
  // 旧状态里的规则编号已失效，只能从头着色（before 已按 grammar 标识比对过滤掉）。
  // 旧代码不以换行结尾时，断点处的那个换行属于上一行，配旧状态会跳过它。
  const rest = before === undefined ? code : code.slice(before.code.length + (before.code.endsWith("\n") ? 0 : 1));
  const options = { lang: name, theme: THEME_NAME, tokenizeMaxLineLength: MAX_LINE_LENGTH };
  const { tokens, grammarState } = loaded.core.codeToTokens(
    rest,
    before?.state === undefined ? options : { ...options, grammarState: before.state },
  );
  const fresh: HighlightLine[] = tokens.map((line) => line.map((token) => ({ text: token.content, color: token.color })));
  // 旧代码以换行结尾时，它的 tokens 末尾多一条空行（那是新一段的起点），拼新行前先去掉，否则两段间多一行。
  const lines = before === undefined ? fresh : [...(before.code.endsWith("\n") ? before.lines.slice(0, -1) : before.lines), ...fresh];
  recent.push({ language: name, code, lines, grammar, state: grammarState });
  if (recent.length > KEPT_RECENT) recent.shift();
  return lines;
}
