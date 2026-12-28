import { t, type TFn } from "../i18n";
import { useLayoutEffect } from "react";
import type { Editor } from "@tiptap/core";
import streamStyles from "./stream.module.css";

// 尾输入编辑器的 combobox 语义 + 建议菜单 a11y 桥。
// 静态语义（role/aria-autocomplete/aria-haspopup/aria-describedby 及 expanded 默认值）走 ProseMirror 的
// attributes；动态三属性（aria-expanded/aria-controls/aria-activedescendant）跟着菜单高亮项走，而高亮项
// 是菜单组件的 React 态、进不了 attributes(state)，故由菜单命令式写编辑器 DOM。
export type A11yElement = Pick<Element, "setAttribute" | "removeAttribute" | "getAttribute">;

// 占位符是 Placeholder 扩展的 ::before 伪元素——伪元素不进无障碍树，读屏用户完全听不到输入提示，
// 故改用 aria-describedby 指向视觉隐藏节点，把真实支持的几路键位念出来（不挂 aria-live，免得逐键播报）。
export function tailEditorHelp(t: TFn): string {
  return t("输入 / 唤出命令，@ 引用工作区文件，↑ 召回历史输入，⌘/Ctrl+Enter 发送。");
}

export function editorComboboxAttrs(helpId: string): Record<string, string> {
  return {
    class: streamStyles.tailEditor,
    "aria-label": t("Thread 编辑器"),
    // role=combobox 覆盖 TipTap 默认的 textbox：候选落在编辑器之外的 listbox 里，按 combobox 口径报。
    // 代价是多行语义不再是 textbox（ARIA 1.2 的 combobox 只认单行，aria-multiline 不许用；
    // w3c/aria#2456 未决），但 textbox 上 aria-expanded/haspopup 不合法，改回去等于丢掉菜单可感知性。
    role: "combobox",
    "aria-autocomplete": "list",
    "aria-haspopup": "listbox",
    // combobox 必须常带 aria-expanded；无菜单即 false（菜单打开时由 setMenuA11y 置 true）。
    "aria-expanded": "false",
    "aria-describedby": helpId,
  };
}

// option 的稳定 id：listboxId 由 React useId() 派生，斜杠与 @ 两套菜单同时挂载也不撞车。
export function menuOptionId(listboxId: string, index: number): string {
  return `${listboxId}-opt-${index}`;
}

// 菜单打开/高亮项变化时写齐三属性（幂等）；无高亮项则不留指向不存在节点的 id。
export function setMenuA11y(el: A11yElement, listboxId: string, activeOptionId: string | null): void {
  el.setAttribute("aria-expanded", "true");
  el.setAttribute("aria-controls", listboxId);
  if (activeOptionId) el.setAttribute("aria-activedescendant", activeOptionId);
  else el.removeAttribute("aria-activedescendant");
}

// 关闭/卸载时回收：只清仍归本菜单的属性。两套菜单不会同时活跃但会先后挂载，
// 无脑清空会把后挂那套刚写好的 controls/expanded 一起抹掉。
// 依赖前提：SlashMenu.allow 拒掉 @ token 内的 /，两套菜单不会同时在屏——否则后挂先卸时
// 本条会把先挂那套的 controls/expanded 一并清掉。
export function releaseMenuA11y(el: A11yElement, listboxId: string): void {
  if (el.getAttribute("aria-controls") === listboxId) {
    el.removeAttribute("aria-controls");
    el.setAttribute("aria-expanded", "false");
  }
  const active = el.getAttribute("aria-activedescendant");
  if (active !== null && active.startsWith(`${listboxId}-opt-`)) el.removeAttribute("aria-activedescendant");
}

// 菜单组件的统一接线（两套菜单同口径）：activeOptionId 非空 = listbox 与高亮项都在屏上；
// 转 null（空候选或卸载）即回收，保证菜单关掉后编辑器 DOM 不残留 aria-expanded="true" 与 stale 的 activedescendant。
export function useMenuA11y(editor: Editor, listboxId: string, activeOptionId: string | null): void {
  useLayoutEffect(() => {
    if (!activeOptionId) return;
    const el = editor.view.dom;
    setMenuA11y(el, listboxId, activeOptionId);
    return () => releaseMenuA11y(el, listboxId);
  }, [editor, listboxId, activeOptionId]);
}
