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

// ---- 目录跟随滚动位置 / 跳转落点 / 可用竖向带：纯几何，单位一律视口 px（getBoundingClientRect 口径） ----

/** 阅读线：滚区视口顶部下 1/3 处。段盒跨过这条线才算「正在读的那条 prompt」。 */
export function readingLineOffset(viewportHeight: number): number {
  return Math.max(0, Math.round(viewportHeight / 3));
}

export interface NavSegRect {
  id: string;
  /** 段根盒上缘。 */
  top: number;
  /** 段根盒下缘。 */
  bottom: number;
}

/** 滚到底的判定容差（px）：scrollTop 是亚像素取整的，滚到极限常差 1px 上下。 */
const BOTTOM_EPSILON = 2;

/** 是否已滚到底（贴着最新消息）。内容不足一屏时 scrollHeight < clientHeight，同样算到底。 */
export function atScrollBottom(scrollTop: number, scrollHeight: number, clientHeight: number): boolean {
  return scrollHeight - scrollTop - clientHeight <= BOTTOM_EPSILON;
}

/**
 * 阅读线所在段：先取跨过阅读线的段（top <= line < bottom）；线落在段间空隙或尾部留白时，
 * 退到线之上最近的一段；线在首段之上（滚到最顶）取首段。segs 须按文档序传入。
 * atBottom（已滚到底）：直接取文档序最后一段。滚到底看的就是最新那条，而末段常常撑不到阅读线
 * （刚发送、回答还没落盘进 seg 时只有用户气泡），不特判就会一直亮上一条 prompt。
 */
export function pickActiveNavId(segs: readonly NavSegRect[], lineY: number, atBottom = false): string | null {
  if (segs.length === 0) return null;
  if (atBottom) return segs[segs.length - 1].id;
  let above: string | null = null;
  for (const s of segs) {
    if (s.top > lineY) break;
    if (s.bottom > lineY) return s.id;
    above = s.id;
  }
  return above ?? segs[0].id;
}

/**
 * 跳转落点距滚区视口顶的最小贴顶边距（px）。与 streamClasses 的「seg `[&[id]]:scroll-mt-3`」同值 12：
 * 跳转本身已改按阅读线算落点、不再读 scroll-margin-top，但 quoteAnchor 的 scrollIntoView 还吃它；
 * 改任一处记得把另一处对齐。
 */
export const NAV_JUMP_TOP_MARGIN = 12;

/**
 * 跳转落点：段高够撑到阅读线时按贴顶边距落，短段（撑不到阅读线会被相邻段抢走高亮）
 * 落到「底缘刚越过阅读线」的位置，保证跳过去的那段真在阅读线上。
 */
export function navJumpOffset(segHeight: number, lineOffset: number, topMargin = NAV_JUMP_TOP_MARGIN): number {
  if (segHeight > lineOffset - topMargin) return topMargin;
  return lineOffset - segHeight + 1;
}

/** 目录高度上限占可用带的比例（与常态细轨的 60vh 上限同量级）。 */
const NAV_BAND_MAX_FRAC = 0.6;

export interface NavRailBand {
  /** 可用带中心（视口 px），直接作为 fixed 目录的 top（配 -translate-y-1/2）。 */
  top: number;
  /** 可用带内目录高度上限（px）。 */
  height: number;
}

/**
 * 目录可用竖向带：视口顶部到「视口底往上 tailReserve」这一段。
 * 尾输入块贴流尾且有 40vh 底部留白（见 streamClasses 的 tailInput），往往吃掉下半屏；
 * 它最靠上也就到「滚到底时」的视口底 - tailReserve（块高 + 块底到内容底的余量，含 .scroll 的内边距），
 * 所以让开它 = 整条带只按这个余量留白，目录永远落在它上方，从不压住它。
 * 吃「余量」而不是它的视口位置（tailTop）：位置每滚一帧都在变，带跟着变会把目录拖着一起滚。
 * tailReserve=null（未量到尾输入）按 0 算，退回整段视口。
 */
export function navRailBand(
  view: { top: number; height: number },
  tailReserve: number | null,
): NavRailBand {
  const reserved = tailReserve === null ? 0 : Math.min(view.height, Math.max(0, tailReserve));
  const bandHeight = Math.max(0, view.height - reserved);
  const height = Math.min(bandHeight, Math.round(view.height * NAV_BAND_MAX_FRAC));
  // 中心取整段可用带的中心（不是封顶后的高度中心）：目录再长也围绕带中心长，不往下压到尾输入。
  return { top: view.top + bandHeight / 2, height };
}
