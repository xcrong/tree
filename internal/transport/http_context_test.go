package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// ctxStore 在 fakeStore 之上覆写 ContextUsage，回固定用量：验 contextDTO 把
// domain.ContextUsage 的 messages/model/providerId 原样透出（修复前响应缺这 3 键）。
type ctxStore struct {
	*fakeStore
	usage domain.ContextUsage
}

func (c *ctxStore) ContextUsage(threadID string) (domain.ContextUsage, error) {
	if _, ok := c.fakeStore.GetThread(threadID); !ok {
		return domain.ContextUsage{}, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
	}
	return c.usage, nil
}

// GET /api/threads/{id}/context 响应必须带 messages/model/providerId，
// 与 engine 算出的 ContextUsage 一致（前端 ContextInfo 与 CONTRACT 已对外承诺这 3 个字段）。
func TestHTTPThreadContextPassesUsageFields(t *testing.T) {
	bus := NewEventBus()
	store := &ctxStore{
		fakeStore: newFakeStore(bus),
		usage: domain.ContextUsage{
			Used: 1200, Limit: 200000, Messages: 7, Threshold: 150000,
			Model: "m-1", ProviderID: "p-1", LimitSource: domain.LimitSourceDefault,
		},
	}
	srv := NewServer(store, bus, "")
	_, thID := newBranchThread(t, srv)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID+"/context", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("context 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["messages"] != float64(7) || got["model"] != "m-1" || got["providerId"] != "p-1" {
		t.Fatalf("context 响应缺 messages/model/providerId: %s", rec.Body.String())
	}
	if got["used"] != float64(1200) || got["limitSource"] != domain.LimitSourceDefault {
		t.Fatalf("既有字段被打断: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/th_404/context", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
	}
}
