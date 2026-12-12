// 复制文本：优先异步 Clipboard API；非安全上下文（无 navigator.clipboard）回退临时 textarea + execCommand。
// 状态栏路径复制与代码块复制按钮共用。
import { log } from "../log";

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (e) {
    log.debug("clipboard.api_failed", "Clipboard API 写入失败，回退 execCommand 路径", e);
    // 落到下面的回退路径，不直接报失败
  }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "0";
    ta.style.left = "0";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  } catch (e) {
    log.warn("clipboard.copy_failed", "复制最终失败（含回退路径）", e);
    return false;
  }
}
