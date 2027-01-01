import { useEffect, useState } from "react";
import { useT } from "../i18n";
import { Icon } from "./icons";
import { dismissToast, getToasts, subscribeToasts, type ToastItem } from "../utils/toast";

const toastKindCls = {
  error: "border-danger",
  success: "border-ok",
  info: "border-accent-line",
};

// toast 宿主：固定角落堆叠（Tailwind 工具类，取值走 --tree-* token）。
// 每条自带 ~4s 自动消失计时；error 条另给手动关闭钮，长错误原文来不及读完也能立刻关掉/留读。
function ToastItemView({ item }: { item: ToastItem }) {
  const t = useT();
  useEffect(() => {
    const timer = window.setTimeout(() => dismissToast(item.id), 4000);
    return () => window.clearTimeout(timer);
  }, [item.id]);

  return (
    <div
      className={`pointer-events-auto flex items-start gap-2 rounded-lg border bg-panel px-3 py-2 text-xs leading-normal text-ink shadow-lg ${toastKindCls[item.kind]}`}
      role={item.kind === "error" ? "alert" : "status"}
    >
      <span className="min-w-0 flex-1 whitespace-pre-wrap break-words">{item.message}</span>
      {item.kind === "error" && (
        <button
          type="button"
          className="shrink-0 cursor-pointer px-1 py-0.5 text-md leading-none text-dim hover:text-ink"
          aria-label={t("关闭通知")}
          onClick={() => dismissToast(item.id)}
        >
          <Icon name="close" />
        </button>
      )}
    </div>
  );
}

export default function ToastHost() {
  const [items, setItems] = useState<readonly ToastItem[]>(() => getToasts());

  useEffect(() => subscribeToasts(setItems), []);

  if (items.length === 0) return null;
  return (
    <div className="pointer-events-none fixed right-4 bottom-[calc(36px+12px)] z-[90] flex w-[min(360px,calc(100vw-32px))] flex-col gap-2 max-[720px]:right-3 max-[720px]:bottom-[calc(44px+12px)]">
      {items.map((item) => (
        <ToastItemView key={item.id} item={item} />
      ))}
    </div>
  );
}
