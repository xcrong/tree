import { useEffect, type ReactNode, type RefObject } from "react";
import { Dialog as BaseDialog } from "@base-ui/react/dialog";
import { ui } from "./primitives";

// 统一弹窗原语：行为层走 Base UI Dialog（焦点陷阱 / Esc / 遮罩点击 /
// 关闭归还焦点 / 背景 inert / 嵌套栈），不再手写。
// 视觉仍套 ui.dialogMask/ui.dialog 原语类，调用方经 maskClassName/className
// 叠加域类；API 与旧手写版一致，调用方零改动。

let openCount = 0;

// 供全局快捷键避让（如 Shift+Tab 切思考强度）：只要有弹窗开着，
// 键盘语义就归弹窗自己，外面不再接管。
export function isDialogOpen(): boolean {
  return openCount > 0;
}

export default function Dialog({
  open,
  onRequestClose,
  label,
  children,
  className = ui.dialog,
  maskClassName = ui.dialogMask,
  initialFocusRef,
}: {
  open: boolean;
  /** 遮罩点击 / Esc 的统一关闭请求：是否真关由调用方守卫决定（如脏确认可拦截）。 */
  onRequestClose: () => void;
  label: string;
  children: ReactNode;
  /** 面板类名（只套既有视觉类）。 */
  className?: string;
  /** 遮罩类名（只套既有视觉类）。 */
  maskClassName?: string;
  /** 指定初始焦点元素（如新建表单的 id 输入框）：不可聚焦时回落首个可聚焦项。 */
  initialFocusRef?: RefObject<HTMLElement | null>;
}) {
  useEffect(() => {
    if (!open) return;
    openCount += 1;
    return () => {
      openCount -= 1;
    };
  }, [open]);

  // SSR（单测 renderToStaticMarkup）无 document，Base UI Portal 不出内容：
  // 直出静态壳，浏览器端恒走 Base UI 行为层。
  if (typeof document === "undefined") {
    if (!open) return null;
    return (
      <div className={maskClassName}>
        <div className={className} role="dialog" aria-modal="true" aria-label={label}>
          {children}
        </div>
      </div>
    );
  }

  return (
    <BaseDialog.Root
      open={open}
      onOpenChange={(next, details) => {
        if (next) return;
        // IME 组字中 / 原生下拉（select）/ textarea 里 Esc 是原生语义，不误关弹窗。
        if (details.reason === "escape-key") {
          const e = details.event as KeyboardEvent;
          const t = e.target as HTMLElement | null;
          if (e.isComposing || e.keyCode === 229) return;
          if (t && (t.tagName === "SELECT" || t.tagName === "TEXTAREA")) return;
          // 标记本拍已处理：Settings 的 window 冒泡监听靠 defaultPrevented
          // 认出「Dialog 已走守卫」，只在放弃确认已上膛时补取消确认。
          e.preventDefault();
        }
        onRequestClose();
      }}
    >
        <BaseDialog.Portal keepMounted>
        <BaseDialog.Backdrop className={maskClassName} />
        <BaseDialog.Popup
          className={className}
          aria-label={label}
          initialFocus={initialFocusRef ?? true}
        >
          {children}
        </BaseDialog.Popup>
      </BaseDialog.Portal>
    </BaseDialog.Root>
  );
}
