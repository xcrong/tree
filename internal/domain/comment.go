package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// CommentStatus 是边注评论的生命周期状态：open|resolved。
// 评论是独立于消息流的 Thread 展示/批注对象，不进模型上下文、不 bump Thread.Rev、不写 meta.json。
type CommentStatus string

const (
	CommentStatusOpen     CommentStatus = "open"
	CommentStatusResolved CommentStatus = "resolved"
)

// 评论文本上限（按 rune 计，防极端长选区/长评拖慢 comments.json 读写与边注布局）。
const (
	MaxCommentExcerptRunes = 4000
	MaxCommentBodyRunes    = 20000
)

// Comment 是 Thread 历史正文选区上的一条边注评论。
// 落盘形态无 json tag（PascalCase，与 meta.json/thread.jsonl 同口径）；
// 线上小写键由 transport 的 commentDTO/入参结构体各写一份，领域层不背 wire 契约。
type Comment struct {
	ID        string
	ThreadID  string
	Anchor    QuoteAnchor
	Excerpt   string
	Body      string
	Status    CommentStatus
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CommentInput 是创建评论的入参：锚、被引摘录与评论正文。
type CommentInput struct {
	Anchor  QuoteAnchor
	Excerpt string
	Body    string
}

// CommentPatch 是更新评论的入参：指针区分「省略」与「置空」（置空体校验会拒）。
type CommentPatch struct {
	Body   *string
	Status *CommentStatus
}

// NewCommentID 生成 cm_ + 16 位随机小写字母数字（复用附件随机段口径）。
func NewCommentID() (string, error) {
	lower, err := randomLower(16)
	if err != nil {
		return "", err
	}
	return "cm_" + lower, nil
}

// validCommentID 校验评论 ID：cm_ 前缀、防路径逃逸（与 validThreadID 同口径）。
func validCommentID(id string) error {
	return validPrefixedID("评论", "cm_", id)
}

// SanitizeCommentID 返回合法的 cm_ 评论 ID，脏 ID 归空（engine 落盘前清洗，脏 ID 丢弃但不拒整条消息）。
func SanitizeCommentID(id string) string {
	if validCommentID(id) != nil {
		return ""
	}
	return id
}

// validCommentStatus 判定状态白名单。
func validCommentStatus(s CommentStatus) bool {
	return s == CommentStatusOpen || s == CommentStatusResolved
}

// 锚字段上限（rune）：防外部直接调 API 时把超大锚写入 comments.json 拖慢读写与布局。
// 前端 captureQuoteAnchor 实际值更小（lead/tail ≤120、prefix/suffix ≤32）。
const (
	maxCommentAnchorEdgeRunes = 512
	maxCommentAnchorCtxRunes  = 128
	maxCommentAnchorKeyLen    = 128
)

// isSafeAnchorKey 限定 seg/block 键字符集（与前端 SAFE_KEY 同口径）：
// 只允许字母数字下划线连字符，拒绝空白/引号/路径字符。
func isSafeAnchorKey(s string) bool {
	if len(s) > maxCommentAnchorKeyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// validateCommentAnchor 校验定位锚：Lead 必填，各字段带上限，seg/block 限安全键。
func validateCommentAnchor(a QuoteAnchor) error {
	if strings.TrimSpace(a.Lead) == "" {
		return fmt.Errorf("评论定位锚 Lead 不能为空")
	}
	if n := utf8.RuneCountInString(a.Lead); n > maxCommentAnchorEdgeRunes {
		return fmt.Errorf("评论定位锚 Lead 过长（%d 字，上限 %d 字）", n, maxCommentAnchorEdgeRunes)
	}
	if n := utf8.RuneCountInString(a.Tail); n > maxCommentAnchorEdgeRunes {
		return fmt.Errorf("评论定位锚 Tail 过长（%d 字，上限 %d 字）", n, maxCommentAnchorEdgeRunes)
	}
	if n := utf8.RuneCountInString(a.Prefix); n > maxCommentAnchorCtxRunes {
		return fmt.Errorf("评论定位锚 Prefix 过长（%d 字，上限 %d 字）", n, maxCommentAnchorCtxRunes)
	}
	if n := utf8.RuneCountInString(a.Suffix); n > maxCommentAnchorCtxRunes {
		return fmt.Errorf("评论定位锚 Suffix 过长（%d 字，上限 %d 字）", n, maxCommentAnchorCtxRunes)
	}
	if a.Seg != "" && !isSafeAnchorKey(a.Seg) {
		return fmt.Errorf("评论定位锚 seg 键非法")
	}
	if a.Block != "" && !isSafeAnchorKey(a.Block) {
		return fmt.Errorf("评论定位锚 block 键非法")
	}
	return nil
}

// validateCommentExcerpt 校验被引摘录：非空、rune 上限。
func validateCommentExcerpt(excerpt string) error {
	if strings.TrimSpace(excerpt) == "" {
		return fmt.Errorf("评论摘录不能为空")
	}
	if n := utf8.RuneCountInString(excerpt); n > MaxCommentExcerptRunes {
		return fmt.Errorf("评论摘录过长（%d 字，上限 %d 字）", n, MaxCommentExcerptRunes)
	}
	return nil
}

// validateCommentBody 校验评论正文：去空白非空、rune 上限；返回去空白后的正文。
func validateCommentBody(body string) (string, error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return "", fmt.Errorf("评论内容不能为空")
	}
	if n := utf8.RuneCountInString(body); n > MaxCommentBodyRunes {
		return "", fmt.Errorf("评论内容过长（%d 字，上限 %d 字）", n, MaxCommentBodyRunes)
	}
	return trimmed, nil
}

// NewComment 校验入参并构造一条新评论；ID/时间戳由领域层盖章。
func NewComment(threadID string, in CommentInput) (Comment, error) {
	if err := validateCommentExcerpt(in.Excerpt); err != nil {
		return Comment{}, err
	}
	body, err := validateCommentBody(in.Body)
	if err != nil {
		return Comment{}, err
	}
	if err := validateCommentAnchor(in.Anchor); err != nil {
		return Comment{}, err
	}
	id, err := NewCommentID()
	if err != nil {
		return Comment{}, err
	}
	now := time.Now().UTC()
	return Comment{
		ID: id, ThreadID: threadID, Anchor: in.Anchor,
		Excerpt: in.Excerpt, Body: body, Status: CommentStatusOpen,
		CreatedAt: now, UpdatedAt: now,
	}, nil
}

// ApplyCommentPatch 校验并应用补丁，返回更新后的评论（不原地改调用方的值）。
func ApplyCommentPatch(c Comment, patch CommentPatch) (Comment, error) {
	if patch.Body == nil && patch.Status == nil {
		return c, fmt.Errorf("评论更新内容不能为空")
	}
	if patch.Body != nil {
		body, err := validateCommentBody(*patch.Body)
		if err != nil {
			return c, err
		}
		c.Body = body
	}
	if patch.Status != nil {
		if !validCommentStatus(*patch.Status) {
			return c, fmt.Errorf("评论状态非法 %q", string(*patch.Status))
		}
		c.Status = *patch.Status
	}
	c.UpdatedAt = time.Now().UTC()
	return c, nil
}

// sortComments 创建时间升序、同刻按 ID 稳序：边注栏与 SSE 列表口径一致。
func sortComments(comments []Comment) {
	sort.SliceStable(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Equal(comments[j].CreatedAt) {
			return comments[i].CreatedAt.Before(comments[j].CreatedAt)
		}
		return comments[i].ID < comments[j].ID
	})
}
