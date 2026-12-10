// 空等位格言轮播：树木主题座右铭 + 一条真实使用小贴士，每 5s 换一条。
// 只挂在空等位（LiveMarkdown 无字时），有字即卸载；换条时淡入上浮。
import { useEffect, useState } from "react";

const MOTTOS: { kind: "motto" | "tip"; text: string }[] = [
  { kind: "motto", text: "树高千丈，叶落归根" },
  { kind: "motto", text: "九层之台，起于累土" },
  { kind: "motto", text: "十年树木，百年树人" },
  { kind: "motto", text: "独木不成林" },
  { kind: "motto", text: "前人栽树，后人乘凉" },
  { kind: "motto", text: "根本既深，枝叶自茂" },
  { kind: "tip", text: "上翻看历史也不会打断生长，滑到底部自动跟随" },
];

export default function GroveMotto() {
  const [index, setIndex] = useState(0);
  useEffect(() => {
    if (MOTTOS.length < 2) return;
    const id = setInterval(() => setIndex((i) => (i + 1) % MOTTOS.length), 5000);
    return () => clearInterval(id);
  }, []);
  const item = MOTTOS[index];
  return (
    <p className="grove-motto">
      {item.kind === "tip" ? "小贴士 · " : ""}
      <span key={index} className="grove-motto-text">
        {item.text}
      </span>
    </p>
  );
}
