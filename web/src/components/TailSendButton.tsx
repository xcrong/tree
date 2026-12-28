import { Icon } from "./icons";
import { useT } from "../i18n";
import streamStyles from "./stream.module.css";

// 尾输入发送钮：桌面端有 ⌘/Ctrl+↵，尾输入按用户要求就是纯编辑器体验，发送钮连 DOM 都不挂
//（也免得多一个 Tab 焦点与读屏噪音）；只有 (hover: none) 设备（手机/平板，软键盘根本没有这两个键）
// 才需要它。判据运行时读媒体查询而非模块常量：设备能力随会话翻转时能即时生效，测试也能分别注入两端。
export function isNoHoverDevice(): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function" && window.matchMedia("(hover: none)").matches;
}

export default function TailSendButton({
  running,
  disabled,
  onSend,
}: {
  /** Thread 正在跑（BlockStream 按 thread.status 传入）：按钮标「转向」，点击打断当前运行改发新指令。 */
  running: boolean;
  disabled: boolean;
  onSend: () => void;
}) {
  const t = useT();
  if (!isNoHoverDevice()) return null;
  return (
    <div className={streamStyles.tailSendRow}>
      {/* mousedown 先 preventDefault：点钮不让编辑器失焦丢选区；submit 本身会清稿并重新聚焦。 */}
      <button
        type="button"
        className={streamStyles.tailSendBtn}
        disabled={disabled}
        title={running ? t("取消当前运行并改发这条") : t("发送")}
        aria-label={running ? t("转向：取消当前运行并改发这条") : t("发送")}
        onMouseDown={(e) => e.preventDefault()}
        onClick={(e) => {
          e.stopPropagation();
          onSend();
        }}
      >
        <Icon name="arrow-up" size={16} strokeWidth={2} />
        {running ? t("转向") : t("发送")}
      </button>
    </div>
  );
}
