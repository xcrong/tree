// 英文译文 · /btw 侧问域（BtwPanel / useBtw / api/client 的 btw 端点）。
// 键 = t() 第一参中文原文，与 check-i18n 门禁一致；已存在的状态词（运行中/已完成/已取消/已中断/已失败/已复制/复制失败/发送中…/历史）复用既有域，不重复。
const dict: Record<string, string> = {
  "旁路提问": "Side question",
  "不进主对话": "Not added to the transcript",
  "关闭旁路面板": "Close side-question panel",
  "思考中…": "Thinking…",
  "还没有旁路提问": "No side question yet",
  "复制答案": "Copy answer",
  "取消旁路提问": "Cancel side question",
  "继续追问…": "Ask a follow-up…",
  "问一个旁路问题…": "Ask a side question…",
  "追问": "Follow up",
  "提问": "Ask",
  "暂无历史": "No history yet",
  "侧问历史拉取失败：{msg}": "Failed to load side-question history: {msg}",
  "旁路提问失败：{msg}": "Side question failed: {msg}",
  "取消旁路提问失败：{msg}": "Failed to cancel side question: {msg}",
  "后端返回非法旁路提问记录，已拒绝": "Backend returned an invalid side-question record; rejected",
  "旁路提问（/btw 也可以打开）": "Side question (/btw opens it too)",
  "旁路提问运行中（点击展开面板）": "Side question running (click to open panel)",
};

export default dict;
