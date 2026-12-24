import { t } from "../i18n";
import type { Message } from "../types";
import type { NavItem } from "../components/MessageNav";
import { splitSegs } from "./segSplit";
import { segKey } from "./streamKeys";

// 右侧目录纯构建：只收真用户发言段（段首 user 含 text/image 块者）。
// SubThread 回调落盘为 user + done 单块（见 backend wakeParent），dispatch 指令同理是
// user + dispatch 单块——splitSegs 只排压缩块，这两类裸奔切段且无 text 可取，
// 目录若照单全收就会每条回调多一条、label 回退成“图片消息”。
// 正文切段口径不动：done/dispatch 卡仍在 SegView 段首渲染，目录只是不收它们。
// runes 截断：中文按字数，不断代理对，超长加 …。
function truncateRunes(s: string, n: number): string {
  const runes = [...s];
  return runes.length > n ? `${runes.slice(0, n).join("")}…` : s;
}

export function buildMsgNavItems(msgs: Message[]): NavItem[] {
  const out: NavItem[] = [];
  for (const s of splitSegs(msgs)) {
    if (s.userIdx === null) continue;
    const blocks = msgs[s.userIdx]?.Blocks ?? [];
    // 非发言段（done 回调 / dispatch 指令 / 空白 text）整段跳过，不产生目录项。
    if (!blocks.some((b) => b.Kind === "image" || (b.Kind === "text" && b.Text.trim()))) continue;
    const firstText = blocks.find((b) => b.Kind === "text" && b.Text.trim());
    // 引用块：目录标签取用户写的评论（Text 是模型侧文本，行首带 `> ` 引用前缀，显示出来是「> 引文首行」）。
    const label = firstText?.Quote?.comment.trim() || firstText?.Text || "";
    const full = label.split("\n")[0]?.trim() ?? "";
    out.push({
      id: `seg-${segKey(msgs, s)}`,
      label: full ? truncateRunes(full, 20) : t("图片消息"),
      title: full || t("图片消息"),
    });
  }
  return out;
}
