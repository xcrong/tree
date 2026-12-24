import { forwardRef } from "react";
import { Extension } from "@tiptap/core";
import { PluginKey } from "@tiptap/pm/state";
import Suggestion, { exitSuggestion, type SuggestionProps } from "@tiptap/suggestion";
import { searchWorkspaceFiles } from "../api/client";
import { log } from "../log";
import { filterFileItems, toFileItems, type FileItem } from "./fileMention";
import { createSuggestionMenuRender, SuggestionMenu, type SuggestionMenuConfig, type SuggestionMenuHandle } from "./suggestionMenu";
import { t, type TFn } from "../i18n";

// @ 文件建议的具名 pluginKey：TailInput 构造 Suggestion、历史召回避让与 Esc/选中后
// exitSuggestion 都用同一把钥匙（不用默认 'suggestion' 键，防与 / 建议插件撞键）。
export const fileSuggestionKey = new PluginKey("fileSuggestion");

type FileMenuHandle = SuggestionMenuHandle;

type FileMenuProps = SuggestionProps<FileItem, FileItem>;

// 面板本体：与 SlashMenu 共用 .slash-popover/.slash-menu/.slash-item 样式，
// 每项出「文件名 + 目录」两段，长目录由 .slash-desc 的省略号收掉。
// wrapper 的 .slash-popover 由 render 工厂给（floating-ui 量测的就是那个 wrapper）。
function fileMenuConfig(t: TFn): SuggestionMenuConfig<FileItem> {
  return {
    pluginKey: fileSuggestionKey,
    listboxIdSuffix: "file-listbox",
    ariaLabel: t("工作区文件"),
    keyOf: (item) => item.path,
    titleOf: (item) => item.path,
    labelOf: (item) => item.base,
    descOf: (item) => item.dir,
    hoverTipOf: (item) => item.path,
  };
}

const FileMenu = forwardRef<FileMenuHandle, FileMenuProps>(function FileMenu(props, ref) {
  return <SuggestionMenu menuRef={ref} props={props} config={fileMenuConfig(t)} />;
});

// @ 文件补全扩展工厂：本模块自持 pluginKey + 菜单组件 + 插件装配（与斜杠那套并列的第二份
// Suggestion，两套互不影响）。
// char="@" + allowedPrefixes=[" ", "\n"]：findSuggestionMatch 把 @ 前一个字符与白名单做单字符比对
// （空 = 行首、空格、或段内 hardBreak 后的行首），故 a@b.com 这种邮箱里不会误弹；
// allowSpaces=false 让 query 遇空格即止（路径里没有空格，敲空格就是不再想补了）。
// allow 只认 paragraph：代码块里的 @ 是待提交的字面量，不该弹菜单。
// items 走异步：插件的 async 管理器自带 debounce + 连打 abort 上一个请求，
// 过期响应不会盖掉新结果；query 过滤在渲染前再算一遍，保证菜单恒匹配当前输入。
const FILE_QUERY_DEBOUNCE_MS = 120;

export function createFileSuggestionExtension(deps: { getThreadId: () => string }) {
  return Extension.create({
    name: "fileSuggestion",
    addProseMirrorPlugins() {
      return [
        Suggestion<FileItem, FileItem>({
          editor: this.editor,
          pluginKey: fileSuggestionKey,
          char: "@",
          allowSpaces: false,
          allowedPrefixes: [" ", "\n"],
          startOfLine: false,
          allow: ({ state, range }) => state.doc.resolve(range.from).parent.type.name === "paragraph",
          placement: "top-start",
          offset: { mainAxis: 6 },
          debounce: FILE_QUERY_DEBOUNCE_MS,
          // 与斜杠同口径：任何文档变更都清掉 dismissed，Esc 关掉后继续打字能重开菜单。
          shouldResetDismissed: ({ transaction }) => transaction.docChanged,
          items: ({ query, signal }) => {
            const tid = deps.getThreadId();
            if (!tid) return [];
            return searchWorkspaceFiles(tid, query, signal)
              .then((paths) => filterFileItems(toFileItems(paths), query))
              .catch((e) => {
                // 连打取消与后端不可用都归空候选：补全是辅助口，不打断输入也不弹错。
                if (!signal.aborted) log.warn("input.files_load_failed", "@ 文件候选加载失败 query=" + query, e);
                return [];
              });
          },
          command: ({ editor, range, props }) => {
            editor.chain().focus().insertContentAt({ from: range.from, to: range.to }, props.insert).run();
            // 插入的是纯文本，不主动 exit 菜单会常驻并让二次 Enter 空转选中（同斜杠口径）。
            exitSuggestion(editor.view, fileSuggestionKey);
          },
          render: createSuggestionMenuRender(FileMenu),
        }),
      ];
    },
  });
}

export default FileMenu;
