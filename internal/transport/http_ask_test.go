package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// AnswerAsk 是 fakeStore 满足 ThreadStore 的最小桩：有 PendingAsk 才受理并清掉。
func (f *fakeStore) AnswerAsk(threadID, askID string, optionIndex int, freeText string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
	}
	if t.PendingAsk == nil {
		return fmt.Errorf("Thread %s 没有待答问题%w", threadID, ErrConflict)
	}
	if askID != "" && askID != t.PendingAsk.ID {
		return fmt.Errorf("问题已变更%w", ErrConflict)
	}
	t.PendingAsk = nil
	return nil
}

// POST /api/threads/{id}/ask/answer：点选 200 清问题；无问题 409；不存在 404。
// 全量快照带 pendingAsk + needsUser（刷新恢复卡片的数据源）。
func TestHTTPAnswerAskRoute(t *testing.T) {
	srv, fake, _ := newTestServer()
	_, thID := newBranchThread(t, srv)
	rec := postJSON(t, srv, "/api/threads/"+thID+"/ask/answer", `{"optionIndex":0}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("无待答问题应 409，实际 %d", rec.Code)
	}
	fake.mu.Lock()
	fake.threads[thID].PendingAsk = &domain.PendingAsk{
		ID: "ask_1", ToolCallID: "call_1", Question: "走哪条？",
		Options:   []domain.AskOption{{Label: "A"}, {Label: "B", Description: "更稳"}},
		CreatedAt: time.Now().UTC(),
	}
	fake.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("全量快照应 200，实际 %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"needsUser":true`, `"pendingAsk"`, `"question":"走哪条？"`, `"label":"B"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("快照缺 %s：%s", want, body)
		}
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/ask/answer", `{"askId":"ask_1","optionIndex":1}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("点选回答应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/th_404/ask/answer", `{"optionIndex":0}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
	}
}
