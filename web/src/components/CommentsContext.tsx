import { createContext, useContext } from "react";
import type { CommentInfo, QuoteAnchor, StreamEvent } from "../types";
import type { CommentCreateInput, CommentPatchInput } from "../api/client";
import type { RevealResult } from "./quoteAnchor";

// App 的 useComments 返回值形状（BlockStream 只透传，不感知拉取/SSE 细节）。
export interface CommentsController {
  comments: CommentInfo[];
  activeId: string | null;
  setActiveId: (id: string | null) => void;
  applyEvent: (ev: StreamEvent) => void;
  create: (input: CommentCreateInput) => Promise<CommentInfo | null>;
  update: (id: string, patch: CommentPatchInput) => Promise<CommentInfo | null>;
  remove: (id: string) => Promise<void>;
}

// 评论操作经 context 下发给 SelectionQuote 与 CommentsRail（BlockStream 提供）：
// 后端 comments.json 是唯一真相，写入 API 后由 SSE 与本地返回幂等合并。
export interface CommentsContextValue {
  comments: CommentInfo[];
  activeId: string | null;
  setActiveId: (id: string | null) => void;
  create: (input: CommentCreateInput) => Promise<CommentInfo | null>;
  update: (id: string, patch: CommentPatchInput) => Promise<CommentInfo | null>;
  remove: (id: string) => Promise<void>;
  reveal: (anchor: QuoteAnchor) => RevealResult;
  /** 跳到侧栏评论卡并回源：激活卡片、定位被引原文；评论已删/锚失效给 toast。 */
  jumpToComment: (id: string) => void;
}

export const CommentsContext = createContext<CommentsContextValue | null>(null);

export function useCommentsContext(): CommentsContextValue | null {
  return useContext(CommentsContext);
}
