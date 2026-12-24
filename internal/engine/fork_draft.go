package engine

import (
	"encoding/json"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// forkDraftDoc 把被分叉的 user 消息块转成新 Thread 的输入草稿（TipTap Doc JSON）：
// 文本块 → 段落（行间 hardBreak）、引用块 → quote 节点（attrs 平铺 8 字段）、
// image 块 → image 节点（attId 指向分叉后复制出的新附件 ID）。
// 形态与前端 tailDrafts.ts / quoteBlock.ts 的落盘口径一致，前端 sanitizeLoadedDraft 才装得回编辑器；
// 无有效块返回 ""（=无草稿）。
func forkDraftDoc(blocks []domain.Block) string {
	content := make([]draftNode, 0, len(blocks))
	for _, b := range blocks {
		switch {
		case b.Kind == "image" && b.Name != "":
			content = append(content, draftNode{Type: "image", Attrs: map[string]any{"attId": b.Name}})
		case b.Kind == "text" && b.Quote != nil:
			q := b.Quote
			// 引文或评论为空的引用块前端装回时会被丢弃、也发不出去，照落盘口径跳过。
			if strings.TrimSpace(q.Text) == "" || strings.TrimSpace(q.Comment) == "" {
				continue
			}
			a := q.Anchor
			content = append(content, draftNode{Type: "quote", Attrs: map[string]any{
				"text": q.Text, "comment": q.Comment,
				"seg": a.Seg, "block": a.Block, "lead": a.Lead, "tail": a.Tail,
				"prefix": a.Prefix, "suffix": a.Suffix,
			}})
		case b.Kind == "text":
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			content = append(content, textParagraphNode(b.Text))
		}
	}
	if len(content) == 0 {
		return ""
	}
	raw, err := json.Marshal(forkDraft{Type: "doc", Content: content})
	if err != nil {
		return ""
	}
	return string(raw)
}

// textParagraphNode 与前端 textParagraph 同口径：整段文本收进一个段落，行间用 hardBreak。
func textParagraphNode(text string) draftNode {
	inline := make([]draftNode, 0)
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			inline = append(inline, draftNode{Type: "hardBreak"})
		}
		if line != "" {
			inline = append(inline, draftNode{Type: "text", Text: line})
		}
	}
	n := draftNode{Type: "paragraph"}
	if len(inline) > 0 {
		n.Content = inline
	}
	return n
}

type forkDraft struct {
	Type    string      `json:"type"`
	Content []draftNode `json:"content"`
}

type draftNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []draftNode    `json:"content,omitempty"`
}
