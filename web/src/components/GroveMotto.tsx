// 工作期间格言轮播：树木主题座右铭 + 一条真实使用小贴士，每 5s 换一条。
// 随整行树林恒挂在 LiveMarkdown 尾部，正文/thinking/tool 到达不卸载；换条时淡入上浮。
import { useEffect, useMemo, useState } from "react";
import { useT } from "../i18n";
import streamStyles from "./stream.module.css";

export default function GroveMotto() {
  const t = useT();
  // 格言原文即字典 key；在组件内随 locale 重算，切语言后立即换译文。
  const mottos = useMemo(
    () => [
      { kind: "motto", text: t("树高千丈，叶落归根") },
      { kind: "motto", text: t("九层之台，起于累土") },
      { kind: "motto", text: t("十年树木，百年树人") },
      { kind: "motto", text: t("独木不成林") },
      { kind: "motto", text: t("前人栽树，后人乘凉") },
      { kind: "motto", text: t("根本既深，枝叶自茂") },
      { kind: "motto", text: t("枝枯根在，春来再发") },
      { kind: "motto", text: t("年轮又添一圈") },
      { kind: "tip", text: t("上翻看历史也不会打断生长，滑到底部自动跟随") },
      { kind: "tip", text: t("输入 @ 补全仓库路径，↑/↓ 翻输入历史") },
      { kind: "tip", text: t("跑中用 steer 追加指令，下一迭代边界消费；硬停才用 Interrupt") },
      { kind: "tip", text: t("同父同时 running 最多 4 个 SubThread，后台 exec 也是 4 个") },
      { kind: "tip", text: t("codemode 用一段 JS 合并多次工具调用，减少往返") },
    ],
    [t],
  );
  const [index, setIndex] = useState(0);
  const [reduceMotion, setReduceMotion] = useState(
    () => window.matchMedia("(prefers-reduced-motion: reduce)").matches,
  );
  useEffect(() => {
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    const onChange = (e: MediaQueryListEvent) => setReduceMotion(e.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  useEffect(() => {
    if (reduceMotion || mottos.length < 2) return;
    const id = setInterval(() => setIndex((i) => (i + 1) % mottos.length), 5000);
    return () => clearInterval(id);
  }, [reduceMotion, mottos.length]);
  const item = mottos[index];
  return (
    <p className={streamStyles.groveMotto} aria-hidden="true" title={item.text}>
      {item.kind === "tip" ? t("小贴士 · ") : ""}
      <span key={index} className={streamStyles.groveMottoText}>
        {item.text}
      </span>
    </p>
  );
}
