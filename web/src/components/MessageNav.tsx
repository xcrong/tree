// 右侧用户消息目录（DeepSeek 式）：长 Thread 右侧一条窄目录，点跳楼层、当前高亮。
// 无 items 时不渲染（空 Thread / 无 user 段）；窄屏由 CSS 直接隐藏。
// navRef 交宿主 BlockStream：目录是 fixed 浮层，竖向带（避开尾输入块）要跟着滚动量测现写，
// 走 ref 写 style 免得每帧 setState 重渲整棵流。

import type { Ref } from "react";
import { useT } from "../i18n";
import { shell } from "./shellClasses";

export interface NavItem {
  id: string;
  label: string;
  title: string;
}

export default function MessageNav({
  items,
  activeId,
  onJump,
  navRef,
}: {
  items: NavItem[];
  activeId: string | null;
  onJump: (id: string) => void;
  navRef?: Ref<HTMLElement>;
}) {
  const t = useT();
  if (items.length === 0) return null;
  return (
    <nav ref={navRef} className={shell.msgNav} data-msg-nav aria-label={t("用户消息目录")}>
      {items.map((it) => {
        const isActive = it.id === activeId;
        return (
          <button
            key={it.id}
            className={`${shell.msgNavItem}${isActive ? ` ${shell.isActive}` : ""}`}
            title={it.title}
            aria-current={isActive ? true : undefined}
            onClick={() => onJump(it.id)}
          >
            <span className={shell.msgNavLabel}>{it.label}</span>
            <span className={shell.msgNavBar} aria-hidden="true" />
          </button>
        );
      })}
    </nav>
  );
}
