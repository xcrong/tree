// 可见内容判定：空等位（小树林）与单棵光标的切换只看“可见字符”。
// 模型常先吐前导空白（换行/空格）才出正文，裸 !== "" 会让 "\n" 提前
// 把 33 棵林换成单棵光标——林没了、正文区肉眼还是空的，即“退化成一棵”。
export function hasVisibleContent(s: string): boolean {
  return s.trim() !== "";
}
