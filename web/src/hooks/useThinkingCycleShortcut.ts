import { useEffect } from "react";
import { isDialogOpen } from "../components/Dialog";
import { cycleThinkingEffort, type ThinkingOption } from "../thinking";
import { useMirrorRef } from "./useMirrorRef";

// Shift+Tab 循环切换当前 Thread 的思考强度（与 ../pi 同键位）：文档级监听，输入框内外同一口径。
// 只认裸 Shift+Tab，下列情形一律放行不抢键：已被更内层 preventDefault（/、@ 菜单选中项、
// 弹窗边界焦点陷阱）、IME 组词期、弹窗打开中、不可改（子线程/离线等调用方判）、选项不足两档。
// 取值走 ref 镜像、监听只绑一次：底栏 status 每帧重建不会反复解绑重绑。
export function useThinkingCycleShortcut(opts: {
  options: readonly ThinkingOption[];
  effort: string;
  disabled: boolean;
  onCycle: (nextEffort: string) => void;
}): void {
  const latest = useMirrorRef(opts);
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Tab" || !event.shiftKey) return;
      if (event.altKey || event.metaKey || event.ctrlKey) return;
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
      // 终端里 Shift+Tab 是 shell 的反向补全；原生表单控件（提交信息框/路径输入等）里它是反向移焦点，
      // 两者都不抢键。输入主战场（contenteditable 编辑器）不在其列，照常切档。
      const target = event.target;
      if (target instanceof Element && target.closest(".xterm, input, textarea, select")) return;
      const { options, effort, disabled, onCycle } = latest.current;
      if (disabled || isDialogOpen()) return;
      const next = cycleThinkingEffort(options, effort);
      if (next === null) return;
      event.preventDefault();
      onCycle(next);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [latest]);
}
