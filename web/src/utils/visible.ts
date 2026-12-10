// 可见内容判定：LiveMarkdown 各块只看“可见字符”决定是否渲染，整行树林恒定在场、不随之切换。
// 模型常先吐前导空白（换行/空格）才出正文，裸 !== "" 会把 "\n" 当正文渲染——
// 正文区肉眼还是空的。树林在 LiveMarkdown 挂载期间恒显示，不受此判定去留。
export function hasVisibleContent(s: string): boolean {
  return s.trim() !== "";
}
