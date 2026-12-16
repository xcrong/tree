import { forwardRef, useId, useImperativeHandle, useState } from "react";
import { Extension } from "@tiptap/core";
import { ReactRenderer } from "@tiptap/react";
import { PluginKey } from "@tiptap/pm/state";
import Suggestion, { exitSuggestion, type SuggestionKeyDownProps, type SuggestionProps } from "@tiptap/suggestion";
import { searchWorkspaceFiles } from "../api/client";
import { log } from "../log";
import { filterFileItems, toFileItems, type FileItem } from "./fileMention";
import { menuOptionId, useMenuA11y } from "./tailEditorA11y";

// @ 文件建议的具名 pluginKey：TailInput 构造 Suggestion、历史召回避让与 Esc/选中后
// exitSuggestion 都用同一把钥匙（不用默认 'suggestion' 键，防与 / 建议插件撞键）。
export const fileSuggestionKey = new PluginKey("fileSuggestion");

export interface FileMenuHandle {
  onKeyDown: (props: SuggestionKeyDownProps) => boolean;
}

type FileMenuProps = SuggestionProps<FileItem, FileItem>;

// 面板本体：与 SlashMenu 同构（同一套 .slash-popover/.slash-menu/.slash-item 样式，
// 不新造第二套），每项出「文件名 + 目录」两段，长目录由 .slash-desc 的省略号收掉。
// wrapper 的 .slash-popover 由 TailInput 侧给（floating-ui 量测的就是那个 wrapper）。
const FileMenu = forwardRef<FileMenuHandle, FileMenuProps>(function FileMenu(props, ref) {
  const { items } = props;
  const [selected, setSelected] = useState(0);
  const [hover, setHover] = useState<number | null>(null);
  const [prevQuery, setPrevQuery] = useState(props.query);
  // query 变化时渲染期归零：打字过滤后回首项（与 SlashMenu 同口径，不用 effect 同步清零）。
  if (prevQuery !== props.query) {
    setPrevQuery(props.query);
    setSelected(0);
    setHover(null);
  }
  // 越界钳回首项：异步结果变短时旧索引不合法。
  const clampedSelected = selected >= items.length ? 0 : selected;
  const hoverItem = hover !== null && hover < items.length ? items[hover] : undefined;
  // listbox 与 option 的 id 前缀取 React useId()：斜杠 / @ 两套菜单同时挂载也不撞 id。
  const uid = useId();
  const listboxId = `${uid}-file-listbox`;
  // 开合与高亮项同步到编辑器 DOM 的 combobox 语义（与 SlashMenu 同口径）：空候选不渲染 listbox，按收起算。
  useMenuA11y(props.editor, listboxId, items.length > 0 ? menuOptionId(listboxId, clampedSelected) : null);

  // 无 deps 数组：每次渲染都重建 handle，保证 onKeyDown 读到最新 items/command/选中项。
  useImperativeHandle(ref, () => ({
    onKeyDown: ({ view, event }: SuggestionKeyDownProps): boolean => {
      // 组词期按键属输入法：插件的 handleKeyDown 不查 composing，菜单若在此选中会顶掉候选确认。
      if (event.isComposing || event.keyCode === 229) return false;
      // 带修饰键的 Enter 是发送（Cmd/Ctrl+Enter）不是选中，交还编辑器的发送守卫。
      if (event.metaKey || event.ctrlKey || event.altKey) return false;
      if (event.key === "Escape" || event.key === "Esc") {
        event.preventDefault();
        exitSuggestion(view, fileSuggestionKey);
        return true;
      }
      if (items.length === 0) return false;
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        const delta = event.key === "ArrowDown" ? 1 : -1;
        setSelected((clampedSelected + delta + items.length) % items.length);
        return true;
      }
      if (event.key === "Enter" || event.key === "Tab" || event.key === "ArrowRight") {
        const pick = items[clampedSelected] ?? items[0];
        if (!pick) return false;
        event.preventDefault();
        props.command(pick);
        return true;
      }
      return false;
    },
  }));

  if (items.length === 0) return null;

  return (
    <>
      {hoverItem && <div className="slash-hover-tip">{hoverItem.path}</div>}
      <div id={listboxId} className="slash-menu" role="listbox" aria-label="工作区文件" onMouseLeave={() => setHover(null)}>
        {items.map((item, i) => (
          <button
            id={menuOptionId(listboxId, i)}
            key={item.path}
            type="button"
            role="option"
            // 选项不进 Tab 序：菜单内导航只走 ↑↓，Tab 不该逐项穿行（Tab 键本身语义不动，仍由 onKeyDown 选中当前项）。
            tabIndex={-1}
            aria-selected={i === clampedSelected}
            className={`slash-item${i === clampedSelected ? " is-active" : ""}`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.command(item)}
            onMouseEnter={() => {
              setSelected(i);
              setHover(i);
            }}
            title={item.path}
          >
            <code>{item.base}</code>
            {item.dir && <span className="slash-desc">{item.dir}</span>}
          </button>
        ))}
      </div>
    </>
  );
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
          render: () => {
            let component: ReactRenderer<FileMenuHandle, SuggestionProps<FileItem, FileItem>> | null = null;
            let unmount: (() => void) | undefined;
            return {
              onStart: (props) => {
                component = new ReactRenderer(FileMenu, {
                  props,
                  editor: props.editor,
                  className: "slash-popover",
                });
                // 与斜杠同一条定位口径：传 onPosition 后插件不再自己写 style，
                // visibility 先藏到定位完成防首帧闪，width 在 mount 前设好供 flip 判空间。
                const el = component.element;
                el.style.visibility = "hidden";
                el.style.width = "max-content";
                unmount = props.mount(el, {
                  onPosition: ({ x, y, placement, strategy }) => {
                    el.style.position = strategy;
                    el.style.left = `${x}px`;
                    el.style.top = `${y}px`;
                    el.dataset.placement = placement;
                    el.style.visibility = "";
                  },
                });
              },
              onUpdate: (props) => {
                component?.updateProps(props);
              },
              onExit: () => {
                unmount?.();
                component?.destroy();
                component = null;
              },
              onKeyDown: (props) => component?.ref?.onKeyDown(props) ?? false,
            };
          },
        }),
      ];
    },
  });
}

export default FileMenu;
