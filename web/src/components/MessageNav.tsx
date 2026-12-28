// 右侧用户消息目录（DeepSeek 式）：长 Thread 右侧一条窄目录，点跳楼层、当前高亮。
// 无 items 时不渲染（空 Thread / 无 user 段）；窄屏由 CSS 直接隐藏。

import { useT } from "../i18n";
import shellStyles from "./shell.module.css";

export interface NavItem {
  id: string;
  label: string;
  title: string;
}

export default function MessageNav({
  items,
  activeId,
  onJump,
}: {
  items: NavItem[];
  activeId: string | null;
  onJump: (id: string) => void;
}) {
  const t = useT();
  if (items.length === 0) return null;
  return (
    <nav className={shellStyles.msgNav} data-msg-nav aria-label={t("用户消息目录")}>
      {items.map((it) => {
        const isActive = it.id === activeId;
        return (
          <button
            key={it.id}
            className={`${shellStyles.msgNavItem}${isActive ? ` ${shellStyles.isActive}` : ""}`}
            title={it.title}
            aria-current={isActive ? true : undefined}
            onClick={() => onJump(it.id)}
          >
            <span className={shellStyles.msgNavLabel}>{it.label}</span>
            <span className={shellStyles.msgNavBar} aria-hidden="true" />
          </button>
        );
      })}
    </nav>
  );
}
