// 错误 toast 的模块级小总线：App 等调用方直接 showToast，不必把回调层层透传到深处组件。
// 宿主（components/Toast）订阅这里渲染；自动消失计时在宿主按条持有，本模块只存队列与订阅。
export type ToastKind = "error" | "info" | "success";

export interface ToastItem {
  id: number;
  message: string;
  kind: ToastKind;
}

type ToastListener = (items: readonly ToastItem[]) => void;

let items: readonly ToastItem[] = [];
let nextId = 1;
const listeners = new Set<ToastListener>();

function emit() {
  for (const listener of listeners) listener(items);
}

export function showToast(message: string, kind: ToastKind = "info"): number {
  const id = nextId++;
  items = [...items, { id, message, kind }];
  emit();
  return id;
}

export function dismissToast(id: number) {
  if (!items.some((item) => item.id === id)) return;
  items = items.filter((item) => item.id !== id);
  emit();
}

export function subscribeToasts(listener: ToastListener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function getToasts(): readonly ToastItem[] {
  return items;
}
