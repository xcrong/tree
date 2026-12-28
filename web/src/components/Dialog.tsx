import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import ui from "./ui.module.css";

// 统一弹窗原语（仅行为层）：焦点陷阱 / Esc / 初始焦点 / 关闭归还 / 背景 inert。
// 不渲染任何视觉：遮罩与面板套 ui.dialogMask/ui.dialog 原语类，
// 调用方经 maskClassName/className 叠加 .prov-modal-mask/.settings-dialog 等域类，
// 外观缺失归 styles，本文件不自带样式。
//
// 嵌套弹窗（ProviderForm 盖在设置弹窗上）靠模块级栈：只有栈顶响应 Tab/Esc，
// 避免内外同时抢焦点或双发关闭。背景 inert 按元素逐个记录「改前是否已 inert」
// 再还原：内层改过的元素在内层关闭时回到外层状态，两层互不误清。
// inert 为开弹窗那刻的兄弟快照；开着期间才挂载的懒加载兄弟节点
// （如右侧面板 Suspense）不在快照内——此时仍有遮罩盖住指针、Tab 陷阱锁住键盘，
// 而弹窗内侧的 Suspense（如设置本体）完全不受影响；inert 也不停渲染/计时， chunk 加载照常。

const FOCUSABLE_SELECTOR = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled]):not([type=\"hidden\"])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[tabindex]:not([tabindex=\"-1\"])",
  "summary",
  "[contenteditable]:not([contenteditable=\"false\"])",
].join(",");

const dialogStack: object[] = [];

// 供全局快捷键避让（如 Shift+Tab 切思考强度）：只要弹窗栈非空，
// 键盘语义就归弹窗（焦点陷阱 / Esc）自己，外面不再接管。
export function isDialogOpen(): boolean {
  return dialogStack.length > 0;
}

function focusableIn(panel: HTMLElement): HTMLElement[] {
  // 每次按键现查：折叠/明细展开、条件按钮、确认行出现都会改变可聚焦集合。
  // getClientRects 为空即不可见（含已收起 <details> 内的项），一并排除。
  return Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => el.getClientRects().length > 0,
  );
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
  const panelRef = useRef<HTMLDivElement>(null);
  const [token] = useState(() => ({}));
  // 关闭回调只认最新引用（与 ImageLightbox 的 onCloseRef 同口径），免得每次渲染重绑监听/重抢焦点。
  const onRequestCloseRef = useRef(onRequestClose);
  useEffect(() => {
    onRequestCloseRef.current = onRequestClose;
  }, [onRequestClose]);

  useEffect(() => {
    if (!open) return;
    const panel = panelRef.current;
    if (!panel) return;
    dialogStack.push(token);
    // 必须在 inert 背景之前记触发元素：背景一旦 inert，其中的当前焦点会被浏览器清掉。
    const previouslyFocused =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;

    // 背景 inert：沿面板的祖先链逐层 inert 兄弟子树，直到 body。
    const inerted = new Map<Element, boolean>();
    let cur: Element = panel;
    while (cur.parentElement) {
      const parent = cur.parentElement;
      for (const child of Array.from(parent.children)) {
        if (child === cur || inerted.has(child)) continue;
        inerted.set(child, child.hasAttribute("inert"));
        child.setAttribute("inert", "");
      }
      cur = parent;
      if (cur === document.body) break;
    }

    const focusables = focusableIn(panel);
    const preferred = initialFocusRef?.current;
    if (preferred && focusables.includes(preferred)) preferred.focus();
    else if (focusables.length > 0) focusables[0].focus();
    else panel.focus();

    const onKeyDown = (e: KeyboardEvent) => {
      if (dialogStack[dialogStack.length - 1] !== token) return;
      if (e.key === "Tab") {
        const list = focusableIn(panel);
        if (list.length === 0) {
          e.preventDefault();
          panel.focus();
          return;
        }
        const first = list[0];
        const last = list[list.length - 1];
        const ae = document.activeElement;
        const inside = ae instanceof Node && panel.contains(ae) && ae !== panel;
        if (e.shiftKey) {
          if (!inside || ae === first) {
            e.preventDefault();
            last.focus();
          }
        } else if (!inside || ae === last) {
          e.preventDefault();
          first.focus();
        }
        return;
      }
      if (e.key !== "Escape") return;
      // IME 组字中 / 原生下拉（select，与设置页既有口径一致）里不触发关闭：
      // Esc 在那些场景是收起组字/下拉的原生语义，冒泡到这里会误关弹窗。
      // textarea 同样豁免：与 Settings 既有守卫叠加后两边同判，行为不漂移。
      if (e.isComposing || e.keyCode === 229) return;
      const t = e.target as HTMLElement | null;
      if (t && (t.tagName === "SELECT" || t.tagName === "TEXTAREA")) return;
      // 只 preventDefault 不停传播：Settings 的 window 冒泡监听靠 defaultPrevented
      // 认出「本拍 Dialog 已处理」，此时仅在放弃确认已上膛时补上「Esc 取消确认」，
      // 否则跳过重复关闭。栈顶判断在最前，嵌套时外层那拍不会先发 onRequestClose。
      e.preventDefault();
      onRequestCloseRef.current();
    };
    document.addEventListener("keydown", onKeyDown, true);

    return () => {
      document.removeEventListener("keydown", onKeyDown, true);
      const idx = dialogStack.indexOf(token);
      if (idx >= 0) dialogStack.splice(idx, 1);
      // 先撤 inert 再还焦点：触发元素在背景子树里，仍 inert 时 focus 会落空。
      for (const [el, hadInert] of inerted) {
        if (!hadInert) el.removeAttribute("inert");
      }
      const ae = document.activeElement;
      if (
        previouslyFocused &&
        previouslyFocused.isConnected &&
        (!ae || ae === document.body || panel.contains(ae))
      ) {
        previouslyFocused.focus();
      }
    };
  }, [open, initialFocusRef, token]);

  if (!open) return null;
  return (
    <div
      className={maskClassName}
      onClick={(e) => {
        if (e.target === e.currentTarget) onRequestCloseRef.current();
      }}
    >
      <div
        ref={panelRef}
        className={className}
        role="dialog"
        aria-modal="true"
        aria-label={label}
        tabIndex={-1}
      >
        {children}
      </div>
    </div>
  );
}
