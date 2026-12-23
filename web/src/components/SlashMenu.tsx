import { forwardRef } from "react";
import { PluginKey } from "@tiptap/pm/state";
import type { SuggestionProps } from "@tiptap/suggestion";
import type { SlashItem } from "./slashItems";
import { SuggestionMenu, type SuggestionMenuConfig, type SuggestionMenuHandle } from "./suggestionMenu";

// 斜杠建议的具名 pluginKey：TailInput 构造 Suggestion 时用同一把钥匙，
// Esc 时 exitSuggestion 才能精确退掉本插件（不用默认 'suggestion' 键防与其它建议插件撞键）。
export const slashSuggestionKey = new PluginKey("slashSuggestion");

export type SlashMenuHandle = SuggestionMenuHandle;

type SlashMenuProps = SuggestionProps<SlashItem, SlashItem>;

// 面板本体：Suggestion render() 用 ReactRenderer 挂它，mount() 定位的是
// ReactRenderer 的 wrapper 元素——wrapper 在 render 工厂侧被赋 .slash-popover 类
//（floating-ui 直接量测 wrapper 尺寸算 flip），本组件只出 hover 条 + 菜单两块，
// 结构仍是 .slash-popover > .slash-hover-tip? + .slash-menu。
const slashMenuConfig: SuggestionMenuConfig<SlashItem> = {
  pluginKey: slashSuggestionKey,
  listboxIdSuffix: "slash-listbox",
  ariaLabel: "斜杠命令",
  keyOf: (item) => `${item.mode}:${item.name}`,
  titleOf: (item) => item.description,
  labelOf: (item) => item.label,
  descOf: (item) => item.description,
  hoverTipOf: (item) => `${item.label}${item.description ? ` — ${item.description}` : ""}`,
};

const SlashMenu = forwardRef<SlashMenuHandle, SlashMenuProps>(function SlashMenu(props, ref) {
  return <SuggestionMenu menuRef={ref} props={props} config={slashMenuConfig} />;
});

export default SlashMenu;
