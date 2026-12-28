import { useId, useImperativeHandle, useState, type ForwardRefExoticComponent, type PropsWithoutRef, type ReactNode, type Ref, type RefAttributes } from "react";
import { ReactRenderer } from "@tiptap/react";
import type { PluginKey } from "@tiptap/pm/state";
import { exitSuggestion, type SuggestionKeyDownProps, type SuggestionProps } from "@tiptap/suggestion";
import { menuOptionId, useMenuA11y } from "./tailEditorA11y";
import streamStyles from "./stream.module.css";

export interface SuggestionMenuHandle {
  onKeyDown: (props: SuggestionKeyDownProps) => boolean;
}

// / 命令与 @ 文件两套菜单仅 pluginKey 与展示字段不同，状态/键盘/a11y 全同构；
// 差异收敛成配置，避免两份逐行复制的实现各自漂移。
export interface SuggestionMenuConfig<TItem> {
  pluginKey: PluginKey;
  // useId() 后缀：两套菜单同时挂载时 listbox/option id 不撞。
  listboxIdSuffix: string;
  ariaLabel: string;
  keyOf: (item: TItem) => string;
  titleOf: (item: TItem) => string;
  labelOf: (item: TItem) => ReactNode;
  descOf: (item: TItem) => ReactNode;
  hoverTipOf: (item: TItem) => ReactNode;
}

function useSuggestionMenu<TItem>(
  props: SuggestionProps<TItem, TItem>,
  config: SuggestionMenuConfig<TItem>,
  menuRef: Ref<SuggestionMenuHandle>,
): {
  clampedSelected: number;
  hoverItem: TItem | undefined;
  listboxId: string;
  clearHover: () => void;
  selectOnHover: (index: number) => void;
} {
  const { items } = props;
  const [selected, setSelected] = useState(0);
  const [hover, setHover] = useState<number | null>(null);
  const [prevQuery, setPrevQuery] = useState(props.query);
  // query 变化时渲染期归零：打字过滤后回首项，不用 effect 同步清零。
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
  const listboxId = `${uid}-${config.listboxIdSuffix}`;
  // 空候选不渲染 listbox，按收起算；开合与高亮项同步到编辑器 DOM 的 combobox 语义。
  useMenuA11y(props.editor, listboxId, items.length > 0 ? menuOptionId(listboxId, clampedSelected) : null);

  // 无 deps 数组：每次渲染都重建 handle，保证 onKeyDown 读到最新 items/command/选中项。
  useImperativeHandle(menuRef, () => ({
    onKeyDown: ({ view, event }: SuggestionKeyDownProps): boolean => {
      // 组词期按键属输入法：插件的 handleKeyDown 不查 composing，菜单若在此选中会顶掉候选确认。
      if (event.isComposing || event.keyCode === 229) return false;
      // 带修饰键的 Enter 是发送（Cmd/Ctrl+Enter）不是选中，交还编辑器的发送守卫。
      if (event.metaKey || event.ctrlKey || event.altKey) return false;
      if (event.key === "Escape" || event.key === "Esc") {
        event.preventDefault();
        exitSuggestion(view, config.pluginKey);
        return true;
      }
      if (items.length === 0) return false;
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        const delta = event.key === "ArrowDown" ? 1 : -1;
        const next = (clampedSelected + delta + items.length) % items.length;
        setSelected(next);
        // 键盘一接管就清掉鼠标悬停候选：否则顶部悬停提示仍指旧项、与高亮打架。
        setHover(null);
        // 菜单限高内滚：把新选中项滚进视口，长列表键盘往下选才看得到选中哪条。
        document.getElementById(menuOptionId(listboxId, next))?.scrollIntoView({ block: "nearest" });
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

  return {
    clampedSelected,
    hoverItem,
    listboxId,
    clearHover: () => setHover(null),
    selectOnHover: (index: number) => {
      setSelected(index);
      setHover(index);
    },
  };
}

export function SuggestionMenu<TItem>({
  menuRef,
  props,
  config,
}: {
  menuRef: Ref<SuggestionMenuHandle>;
  props: SuggestionProps<TItem, TItem>;
  config: SuggestionMenuConfig<TItem>;
}) {
  const { clampedSelected, hoverItem, listboxId, clearHover, selectOnHover } = useSuggestionMenu(props, config, menuRef);
  const { items } = props;
  if (items.length === 0) return null;

  return (
    <>
      {hoverItem && <div className={streamStyles.slashHoverTip}>{config.hoverTipOf(hoverItem)}</div>}
      <div id={listboxId} className={streamStyles.slashMenu} role="listbox" aria-label={config.ariaLabel} onMouseLeave={clearHover}>
        {items.map((item, i) => {
          const desc = config.descOf(item);
          return (
            <button
              id={menuOptionId(listboxId, i)}
              key={config.keyOf(item)}
              type="button"
              role="option"
              // 选项不进 Tab 序：菜单内导航只走 ↑↓，Tab 不该逐项穿行（Tab 键本身语义不动，仍由 onKeyDown 选中当前项）。
              tabIndex={-1}
              aria-selected={i === clampedSelected}
              className={`${streamStyles.slashItem}${i === clampedSelected ? ` ${streamStyles.isActive}` : ""}`}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => props.command(item)}
              onMouseEnter={() => selectOnHover(i)}
              title={config.titleOf(item)}
            >
              <code>{config.labelOf(item)}</code>
              {desc && <span className={streamStyles.slashDesc}>{desc}</span>}
            </button>
          );
        })}
      </div>
    </>
  );
}

type SuggestionMenuComponent<TItem> = ForwardRefExoticComponent<
  PropsWithoutRef<SuggestionProps<TItem, TItem>> & RefAttributes<SuggestionMenuHandle>
>;

// 宿主扩展在菜单开合时还有额外副作用（如 Slash 的快照/重拉命令表），
// 按原时序挂在 ReactRenderer 的 mount/destroy 之后。
interface SuggestionRenderHooks<TItem> {
  onStart?: (props: SuggestionProps<TItem, TItem>) => void;
  onUpdate?: (props: SuggestionProps<TItem, TItem>) => void;
  onExit?: (props: SuggestionProps<TItem, TItem>) => void;
}

// Suggestion.render() 工厂：ReactRenderer 生命周期 + floating-ui 定位两处只用这一份实现。
export function createSuggestionMenuRender<TItem>(
  Component: SuggestionMenuComponent<TItem>,
  hooks?: SuggestionRenderHooks<TItem>,
) {
  return () => {
    let component: ReactRenderer<SuggestionMenuHandle, SuggestionProps<TItem, TItem>> | null = null;
    let unmount: (() => void) | undefined;
    return {
      onStart: (props: SuggestionProps<TItem, TItem>) => {
        component = new ReactRenderer(Component, {
          props,
          editor: props.editor,
          className: streamStyles.slashPopover,
        });
        // 传 onPosition 后插件不再自己写 style（内部直接 return），故这三件要自己补：
        // visibility 隐藏到定位完成防首帧闪在左上角；width 必须在 mount 前设好——首次
        // computePosition 是异步量测，写在回调里对首帧来说太晚，flip 会按错误的宽度判空间。
        // placement 写入 dataset 供 CSS 在 flip 到下方时把悬停条改挂菜单下沿。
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
        hooks?.onStart?.(props);
      },
      onUpdate: (props: SuggestionProps<TItem, TItem>) => {
        component?.updateProps(props);
        hooks?.onUpdate?.(props);
      },
      onExit: (props: SuggestionProps<TItem, TItem>) => {
        unmount?.();
        component?.destroy();
        component = null;
        hooks?.onExit?.(props);
      },
      onKeyDown: (props: SuggestionKeyDownProps): boolean => component?.ref?.onKeyDown(props) ?? false,
    };
  };
}
