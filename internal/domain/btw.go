package domain

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// /btw 侧问（side question）：独立于消息流的旁路问答，落 sidecar
// <storeDir>/<th_ID>/btw/<recordID>.json，不进 thread.jsonl、不 bump Thread.Rev。
// 每个 Thread 可有多个 topic（BtwRecord），每个 topic 由首轮问答 + 若干 follow-up（Turns）组成。

// BtwStatus 是一轮侧问的生命周期状态：running|complete|cancelled|error|interrupted。
// interrupted 只在读取时把遗留的 running 改判得到（进程在跑中退出），绝不自动重发。
type BtwStatus string

const (
	BtwStatusRunning     BtwStatus = "running"
	BtwStatusComplete    BtwStatus = "complete"
	BtwStatusCancelled   BtwStatus = "cancelled"
	BtwStatusError       BtwStatus = "error"
	BtwStatusInterrupted BtwStatus = "interrupted"
)

// MaxBtwQuestionRunes 是单轮提问长度上限（按 rune 计）：防极端长文本拖慢 sidecar 读写与请求构造。
const MaxBtwQuestionRunes = 20000

// BtwTurn 是一轮旁路问答：首轮与 follow-up 都按 Turns 顺序追加，Answer 流式累积。
type BtwTurn struct {
	Question  string    `json:"question"`
	Answer    string    `json:"answer"`
	Status    BtwStatus `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Error     string    `json:"error,omitempty"`
}

// BtwRecord 是一个 /btw topic：Turns[0] 为首轮，其后为 follow-up。
type BtwRecord struct {
	ID       string    `json:"id"`
	ThreadID string    `json:"threadId"`
	Turns    []BtwTurn `json:"turns"`
}

// btwDirName 是每个 Thread 目录下的 sidecar 子目录名。
const btwDirName = "btw"

// NewBtwRecordID 生成 btw_ + 16 位随机小写字母数字（复用附件随机段口径）。
func NewBtwRecordID() (string, error) {
	lower, err := randomLower(16)
	if err != nil {
		return "", err
	}
	return "btw_" + lower, nil
}

// ValidBtwRecordID 校验侧问记录 ID：btw_ 前缀、防路径逃逸（照 validPrefixedID）。
func ValidBtwRecordID(id string) error {
	return validPrefixedID("btw 记录", "btw_", id)
}

// validBtwStatus 判定状态白名单。
func validBtwStatus(s BtwStatus) bool {
	switch s {
	case BtwStatusRunning, BtwStatusComplete, BtwStatusCancelled, BtwStatusError, BtwStatusInterrupted:
		return true
	}
	return false
}

// SanitizeBtwQuestion 去空白并校验提问：空/过长回中文错，返回去空白后的提问。
func SanitizeBtwQuestion(q string) (string, error) {
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return "", fmt.Errorf("旁路提问内容不能为空")
	}
	if n := utf8.RuneCountInString(trimmed); n > MaxBtwQuestionRunes {
		return "", fmt.Errorf("旁路提问过长（%d 字，上限 %d 字）", n, MaxBtwQuestionRunes)
	}
	return trimmed, nil
}

// BtwDir 返回该 Thread 的 btw sidecar 目录：storeDir/<th_ID>/btw。
func BtwDir(dir, id string) (string, error) {
	return ThreadArtifactDir(dir, id, btwDirName)
}

// btwRecordFileName 是单个 topic 的落盘文件名。
func btwRecordFileName(id string) string { return id + ".json" }

// recoverBtwRecord 把遗留 running 轮改判为 interrupted —— 只改视图，不写盘（读完即用）。
func recoverBtwRecord(rec BtwRecord) BtwRecord {
	for i := range rec.Turns {
		if rec.Turns[i].Status == BtwStatusRunning {
			rec.Turns[i].Status = BtwStatusInterrupted
		}
	}
	return rec
}

// validateBtwRecord 校验记录形状（ID/归属/轮次/状态），脏数据直接回错（读取路径 warn 跳过）。
func validateBtwRecord(rec BtwRecord, threadID string) error {
	if err := ValidBtwRecordID(rec.ID); err != nil {
		return err
	}
	if rec.ThreadID != threadID {
		return fmt.Errorf("btw 记录 %s 归属不符（期望 %s，实际 %s）", rec.ID, threadID, rec.ThreadID)
	}
	if len(rec.Turns) == 0 {
		return fmt.Errorf("btw 记录 %s 没有任何轮次", rec.ID)
	}
	for i := range rec.Turns {
		if !validBtwStatus(rec.Turns[i].Status) {
			return fmt.Errorf("btw 记录 %s 第 %d 轮状态非法 %q", rec.ID, i, string(rec.Turns[i].Status))
		}
	}
	return nil
}

// SortBtwRecords 首轮创建时间升序、同刻按 ID 稳序（列表/历史口径一致）。
func SortBtwRecords(recs []BtwRecord) {
	key := func(rec BtwRecord) time.Time {
		if len(rec.Turns) == 0 {
			return time.Time{}
		}
		return rec.Turns[0].CreatedAt
	}
	sort.SliceStable(recs, func(i, j int) bool {
		ti, tj := key(recs[i]), key(recs[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return recs[i].ID < recs[j].ID
	})
}

// LoadBtwRecord 读单个 topic（storeDir/<th_ID>/btw/<recordID>.json）。
// 文件不存在回 exists=false；损坏/读失败回 error。running 轮按 recoverBtwRecord 改判 interrupted。
func LoadBtwRecord(dir, threadID, recordID string) (BtwRecord, bool, error) {
	if dir == "" {
		return BtwRecord{}, false, fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(threadID); err != nil {
		return BtwRecord{}, false, err
	}
	if err := ValidBtwRecordID(recordID); err != nil {
		return BtwRecord{}, false, err
	}
	btwDir, err := BtwDir(dir, threadID)
	if err != nil {
		return BtwRecord{}, false, err
	}
	raw, err := os.ReadFile(filepath.Join(btwDir, btwRecordFileName(recordID)))
	if os.IsNotExist(err) {
		return BtwRecord{}, false, nil
	}
	if err != nil {
		return BtwRecord{}, false, fmt.Errorf("btw 记录 %s 读取失败: %w", recordID, err)
	}
	var rec BtwRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return BtwRecord{}, false, fmt.Errorf("btw 记录 %s 文件损坏: %w", recordID, err)
	}
	if rec.ID != recordID {
		return BtwRecord{}, false, fmt.Errorf("btw 记录 %s 文件名与 ID 不符（实际 %s）", recordID, rec.ID)
	}
	if err := validateBtwRecord(rec, threadID); err != nil {
		return BtwRecord{}, false, err
	}
	return recoverBtwRecord(rec), true, nil
}

// LoadBtwRecords 读该 Thread 的全部 btw sidecar 历史（首轮创建时间升序）。
// 目录不存在视为无历史（空列表，不报错）；坏文件/ID 不符一律 warn 跳过，不拖垮其余记录。
func LoadBtwRecords(dir, threadID string) ([]BtwRecord, error) {
	if dir == "" {
		return nil, fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(threadID); err != nil {
		return nil, err
	}
	btwDir, err := BtwDir(dir, threadID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(btwDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Thread %s btw 目录读失败: %w", threadID, err)
	}
	out := make([]BtwRecord, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		rec, ok, rerr := LoadBtwRecord(dir, threadID, id)
		if rerr != nil {
			slog.Warn("btw 记录损坏已跳过", "thread", threadID, "file", name, "err", rerr.Error())
			continue
		}
		if !ok {
			continue
		}
		out = append(out, rec)
	}
	SortBtwRecords(out)
	return out, nil
}

// SaveBtwRecord 原子写单个 topic（storeDir/<th_ID>/btw/<recordID>.json，tmp+rename 0600）。
// 校验 ID/归属/状态；空时间戳补齐，Turns 为 nil 归 []。
func SaveBtwRecord(dir, threadID string, rec BtwRecord) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(threadID); err != nil {
		return err
	}
	if len(rec.Turns) == 0 {
		return fmt.Errorf("btw 记录 %s 没有任何轮次", rec.ID)
	}
	now := time.Now().UTC()
	for i := range rec.Turns {
		if rec.Turns[i].CreatedAt.IsZero() {
			rec.Turns[i].CreatedAt = now
		}
		if rec.Turns[i].UpdatedAt.IsZero() {
			rec.Turns[i].UpdatedAt = rec.Turns[i].CreatedAt
		}
	}
	if err := validateBtwRecord(rec, threadID); err != nil {
		return err
	}
	btwDir, err := BtwDir(dir, threadID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("btw 记录 %s 编码失败: %w", rec.ID, err)
	}
	raw = append(raw, '\n')
	return atomicWriteFile(btwDir, btwRecordFileName(rec.ID), raw, threadID)
}
