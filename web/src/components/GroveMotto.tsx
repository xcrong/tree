// 工作期间格言轮播：树木主题座右铭 + 一条真实使用小贴士，每 5s 换一条。
// 随整行树林恒挂在 LiveMarkdown 尾部，正文/thinking/tool 到达不卸载；换条时淡入上浮。
import { useEffect, useState } from "react";

const MOTTOS: { kind: "motto" | "tip"; text: string }[] = [
  { kind: "motto", text: "树高千丈，叶落归根" },
  { kind: "motto", text: "九层之台，起于累土" },
  { kind: "motto", text: "十年树木，百年树人" },
  { kind: "motto", text: "独木不成林" },
  { kind: "motto", text: "前人栽树，后人乘凉" },
  { kind: "motto", text: "根本既深，枝叶自茂" },
  { kind: "motto", text: "岁寒知松柏" },
  { kind: "motto", text: "雪压青松挺且直" },
  { kind: "motto", text: "墙角数枝梅，凌寒独自开" },
  { kind: "motto", text: "梅香自苦寒来" },
  { kind: "motto", text: "千树万树梨花开" },
  { kind: "motto", text: "暗香浮动月黄昏" },
  { kind: "motto", text: "枝枯根在，春来再发" },
  { kind: "motto", text: "冰封三尺，根下有暖" },
  { kind: "motto", text: "朔风劲，根系牢" },
  { kind: "motto", text: "年轮又添一圈" },
  { kind: "motto", text: "冬有冬藏，树有年轮" },
  { kind: "motto", text: "岁末盘根，静蓄新芽" },
  { kind: "motto", text: "要想富，先撸树" },
  { kind: "tip", text: "上翻看历史也不会打断生长，滑到底部自动跟随" },
];

export default function GroveMotto() {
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
    if (reduceMotion || MOTTOS.length < 2) return;
    const id = setInterval(() => setIndex((i) => (i + 1) % MOTTOS.length), 5000);
    return () => clearInterval(id);
  }, [reduceMotion]);
  const item = MOTTOS[index];
  return (
    <p className="grove-motto" aria-hidden="true">
      {item.kind === "tip" ? "小贴士 · " : ""}
      <span key={index} className="grove-motto-text">
        {item.text}
      </span>
    </p>
  );
}
