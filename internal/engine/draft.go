package engine

import (
	"encoding/json"
	"fmt"

	"github.com/xcrong/tree/internal/apicontract"
)

// MaxDraftBytes 是输入草稿上限：TipTap Doc JSON 字符串按字节计，超限 400 拒绝。
// 草稿只是未发送的输入态（文本+已上传图片引用），正常几 KB；20 万字节足够容纳长文，
// 防前端误发超大文档拖慢状态库单事务写入。
const MaxDraftBytes = 200 * 1024

// validateDraft 校验草稿：空=清除；非空须为有效 JSON 对象且不超限。
// 只做形状门槛（对象即可，Doc 细节由前端 TipTap schema 保证），不解析业务语义。
func validateDraft(draft string) error {
	if draft == "" {
		return nil
	}
	if len(draft) > MaxDraftBytes {
		return fmt.Errorf("草稿过大（%d 字节，上限 %d）", len(draft), MaxDraftBytes)
	}
	if !json.Valid([]byte(draft)) {
		return fmt.Errorf("草稿非有效 JSON")
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(draft), &v); err != nil {
		return fmt.Errorf("草稿须为 JSON 对象: %v", err)
	}
	return nil
}

// SetDraft 写该Thread的未发送输入草稿（Thread/SubThread 共用 th_ 序列，先主后子）。
// draft 为 TipTap Doc JSON 字符串，空=清除；合法即入内存并随 meta 落盘（save 口径同强度绑定）。
// 归档不拦（归档态也允许留草稿，取消归档后可继续发）；不存在回中文错（404 口径）。
func (e *Engine) SetDraft(threadID, draft string) error {
	if err := validateDraft(draft); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.ensureBigLocked(threadID) {
		// 大字段读失败也要显式报错（不能静默成功，否则草稿丢失且内存零值会被当成真相），
		// 但不能回 404：会话是存在的，只是状态库没读成。
		return e.convUnreachableErrLocked(threadID)
	}
	if t, ok := e.threads[threadID]; ok {
		t.Draft = draft
		e.markBigDirtyLocked(threadID)
		e.saveThreadLocked(t)
		return nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		s.Draft = draft
		e.markBigDirtyLocked(threadID)
		e.saveSubThreadLocked(s)
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}
