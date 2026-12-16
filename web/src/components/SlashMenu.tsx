import { forwardRef, useImperativeHandle, useState } from "react";
import { PluginKey } from "@tiptap/pm/state";
import { exitSuggestion, type SuggestionKeyDownProps, type SuggestionProps } from "@tiptap/suggestion";
import type { SlashItem } from "./slashItems";

// 斜杠建议的具名 pluginKey：TailInput 构造 Suggestion 时用同一把钥匙，
// Esc 时 exitSuggestion 才能精确退掉本插件（不用默认 'suggestion' 键防与其它建议插件撞键）。
export const slashSuggestionKey = new PluginKey("slashSuggestion");

export interface SlashMenuHandle {
  onKeyDown: (props: SuggestionKeyDownProps) => boolean;
}

type SlashMenuProps = SuggestionProps<SlashItem, SlashItem>;

// 面板本体：Suggestion render() 用 ReactRenderer 挂它，mount() 定位的是
// ReactRenderer 的 wrapper 元素——wrapper 在 TailInput 侧被赋 .slash-popover 类
// （floating-ui 直接量测 wrapper 尺寸算 flip），本组件只出 hover 条 + 菜单两块，
// 结构仍是 .slash-popover > .slash-hover-tip? + .slash-menu。
// 选中项状态组件内维护；query 变化时渲染期归零（打字过滤后回首项，与旧手写版一致）。
const SlashMenu = forwardRef<SlashMenuHandle, SlashMenuProps>(function SlashMenu(props, ref) {
  const { items } = props;
  const [selected, setSelected] = useState(0);
  const [hover, setHover] = useState<number | null>(null);
  const [prevQuery, setPrevQuery] = useState(props.query);
  if (prevQuery !== props.query) {
    setPrevQuery(props.query);
    setSelected(0);
    setHover(null);
  }
  // 越界钳回首项：items 变短时旧索引不合法，直接渲染期判，不用 effect 同步清零。
  const clampedSelected = selected >= items.length ? 0 : selected;
  const hoverItem = hover !== null && hover < items.length ? items[hover] : undefined;

  // 无 deps 数组：每次渲染都重建 handle，保证 onKeyDown 读到最新 items/command/选中项。
  useImperativeHandle(ref, () => ({
    onKeyDown: ({ view, event }: SuggestionKeyDownProps): boolean => {
      // 组词期按键属输入法：插件的 handleKeyDown 不查 composing，菜单若在此选中会顶掉候选确认。
      if (event.isComposing || event.keyCode === 229) return false;
      // 带修饰键的 Enter 是发送（Cmd/Ctrl+Enter）不是选中，交还编辑器的发送守卫。
      if (event.metaKey || event.ctrlKey || event.altKey) return false;
      if (event.key === "Escape" || event.key === "Esc") {
        event.preventDefault();
        exitSuggestion(view, slashSuggestionKey);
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
      {hoverItem && (
        <div className="slash-hover-tip">
          {hoverItem.label}
          {hoverItem.description ? ` — ${hoverItem.description}` : ""}
        </div>
      )}
      <div className="slash-menu" role="listbox" aria-label="斜杠命令" onMouseLeave={() => setHover(null)}>
        {items.map((item, i) => (
          <button
            key={`${item.mode}:${item.name}`}
            type="button"
            role="option"
            aria-selected={i === clampedSelected}
            className={`slash-item${i === clampedSelected ? " is-active" : ""}`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.command(item)}
            onMouseEnter={() => {
              setSelected(i);
              setHover(i);
            }}
            title={item.description}
          >
            <code>{item.label}</code>
            {item.description && <span className="slash-desc">{item.description}</span>}
          </button>
        ))}
      </div>
    </>
  );
});

export default SlashMenu;
