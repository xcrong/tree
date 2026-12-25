package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// 每个 Thread 目录一个 comments.json：存该 Thread 的边注评论数组（缺文件=空；损坏=返回 error，
// 调用方记日志按空处理）。删 Thread 目录时随 RemoveAll 级联，无需额外清理。
const commentsFileName = "comments.json"

// LoadComments 读 threads/<th_ID>/comments.json：缺文件返回空，损坏/读失败返回 error。
// dir 为 storeDir，id 为 th_ 前缀；路径与 ID 校验照 LoadThreadMessages 口径防逃逸。
func LoadComments(dir, id string) ([]Comment, error) {
	if dir == "" {
		return nil, fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return nil, err
	}
	p := filepath.Join(threadDir(dir, id), commentsFileName)
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Thread %s 评论读失败: %w", id, err)
	}
	var comments []Comment
	if err := json.Unmarshal(raw, &comments); err != nil {
		return nil, fmt.Errorf("Thread %s 评论文件损坏: %w", id, err)
	}
	sortComments(comments)
	return comments, nil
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

// SaveComments 原子重写 threads/<th_ID>/comments.json（tmp+rename 0600）。
// 空列表落 []（不落 null）；ID/路径校验与 LoadComments 同口径。
func SaveComments(dir, id string, comments []Comment) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	for i := range comments {
		c := &comments[i]
		if err := validCommentID(c.ID); err != nil {
			return err
		}
		if c.ThreadID != id {
			return fmt.Errorf("评论 %s 归属不符（期望 %s，实际 %s）", c.ID, id, c.ThreadID)
		}
		if !validCommentStatus(c.Status) {
			return fmt.Errorf("评论 %s 状态非法 %q", c.ID, string(c.Status))
		}
		if c.CreatedAt.IsZero() {
			c.CreatedAt = time.Now().UTC()
		}
	}
	out := comments
	if out == nil {
		out = []Comment{}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("Thread %s 评论编码失败: %w", id, err)
	}
	raw = append(raw, '\n')
	return atomicWriteFile(threadDir(dir, id), commentsFileName, raw, id)
}
