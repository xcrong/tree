// 英文译文 · 边注评论域（CommentsRail / SelectionQuote / useComments）。
// 键 = t() 第一参中文原文，与 check-i18n 门禁一致；公共键（删除/取消/确认删除？/保存中…）已在其它域登记，不重复。
const dict: Record<string, string> = {
  "边注评论": "Margin comments",
  "批注": "Comments",
  "批注 {count}": "Comments {count}",
  "没有未解决的批注": "No unresolved comments",
  "已解决": "Resolve",
  "重新打开": "Reopen",
  "未找到被引原文": "Quoted source not found",
  "评论已不存在或已删除": "Comment no longer exists or was deleted",
  "跳到评论": "Jump to comment",
  "插入编辑框": "Insert into editor",
  "编辑评论正文": "Edit comment body",
  "存为评论": "Save as comment",
  "后端返回非法评论 ID，已拒绝该评论": "Backend returned an invalid comment ID; comment rejected",
};

export default dict;
