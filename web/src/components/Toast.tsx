import { useEffect, useState } from "react";
import { useT } from "../i18n";
import { Icon } from "./icons";
import { dismissToast, getToasts, subscribeToasts, type ToastItem } from "../utils/toast";
import shellStyles from "./shell.module.css";

const toastKindCls = {
  error: shellStyles.toastItemError,
  success: shellStyles.toastItemSuccess,
  info: shellStyles.toastItemInfo,
};

// toast 宿主：固定角落堆叠（样式由 shell.module.css 按 toast/toast-item 钩子补，本组件只留 className）。
// 每条自带 ~4s 自动消失计时；error 条另给手动关闭钮，长错误原文来不及读完也能立刻关掉/留读。
function ToastItemView({ item }: { item: ToastItem }) {
  const t = useT();
  useEffect(() => {
    const timer = window.setTimeout(() => dismissToast(item.id), 4000);
    return () => window.clearTimeout(timer);
  }, [item.id]);

  return (
    <div
      className={`${shellStyles.toastItem} ${toastKindCls[item.kind]}`}
      role={item.kind === "error" ? "alert" : "status"}
    >
      <span className={shellStyles.toastMessage}>{item.message}</span>
      {item.kind === "error" && (
        <button
          type="button"
          className={shellStyles.toastClose}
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
    <div className={shellStyles.toast}>
      {items.map((item) => (
        <ToastItemView key={item.id} item={item} />
      ))}
    </div>
  );
}
