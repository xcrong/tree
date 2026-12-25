package transport

import (
	"net/http"

	"github.com/xcrong/tree/internal/domain"
)

// commentCreateRequest 是 POST /api/threads/{id}/comments 的请求体（小驼峰键）。
type commentCreateRequest struct {
	Anchor  *anchorDTO `json:"anchor"`
	Excerpt string     `json:"excerpt"`
	Body    string     `json:"body"`
}

// commentPatchRequest 是 PATCH /api/threads/{id}/comments/{commentId} 的请求体：
// 指针区分省略与显式赋值；校验在 domain 层，违反回 400。
type commentPatchRequest struct {
	Body   *string               `json:"body"`
	Status *domain.CommentStatus `json:"status"`
}

// listComments 返回数组 + X-Event-Cursor（与 listInbox 同口径）。
func (s *Server) listComments(w http.ResponseWriter, r *http.Request) {
	cur := s.snapshotCursor()
	list, err := s.eng.ListComments(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeSnapshot(w, http.StatusOK, cur, toComments(list))
}

// createComment 创建一条边注评论并返回 commentDTO。
func (s *Server) createComment(w http.ResponseWriter, r *http.Request) {
	var req commentCreateRequest
	if !decodeBody(w, r, &req) {
		return
	}
	in := domain.CommentInput{Excerpt: req.Excerpt, Body: req.Body}
	if a := req.Anchor; a != nil {
		in.Anchor = domain.QuoteAnchor{
			Seg: a.Seg, Block: a.Block, Lead: a.Lead,
			Tail: a.Tail, Prefix: a.Prefix, Suffix: a.Suffix,
		}
	}
	c, err := s.eng.CreateComment(r.PathValue("id"), in)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, toComment(c))
}

// updateComment 改正文或状态并返回更新后的 commentDTO。
func (s *Server) updateComment(w http.ResponseWriter, r *http.Request) {
	var req commentPatchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	c, err := s.eng.UpdateComment(r.PathValue("id"), r.PathValue("commentId"), domain.CommentPatch{
		Body: req.Body, Status: req.Status,
	})
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, toComment(c))
}

// deleteComment 删除单条评论，成功回 {}。
func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.DeleteComment(r.PathValue("id"), r.PathValue("commentId")); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
