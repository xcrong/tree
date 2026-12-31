package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// superFakeStore 在 fakeStore 上补 EnsureSuperThread（可选接口断言路径）。
type superFakeStore struct {
	*fakeStore
	super domain.Thread
	calls int
}

func (f *superFakeStore) EnsureSuperThread() (domain.Thread, error) {
	f.calls++
	if f.super.ID == "" {
		f.super = domain.Thread{
			ID: "th_99", Kind: domain.KindSuper, Title: domain.SuperThreadTitle,
			Status: domain.StatusPending,
		}
	}
	return f.super, nil
}

// GET /api/super ensure 单例并回 thread summary 同形 DTO（kind:"super"、branchId:""），
// 重复 GET 同一 ID。
func TestGetSuper(t *testing.T) {
	bus := NewEventBus()
	store := &superFakeStore{fakeStore: newFakeStore(bus)}
	srv := NewServer(store, bus, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var first, second map[string]any
	for i, out := range []*map[string]any{&first, &second} {
		resp, err := http.Get(ts.URL + "/api/super")
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("第 %d 次 GET /api/super 状态 %d", i+1, resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if first["id"] != "th_99" || second["id"] != "th_99" {
		t.Fatalf("两次 GET 应同一单例: %v / %v", first["id"], second["id"])
	}
	if first["kind"] != "super" || first["title"] != "Super Tree" || first["branchId"] != "" {
		t.Fatalf("summary 形态不符: %v", first)
	}
	if store.calls != 2 {
		t.Fatalf("每次 GET 都应 ensure,实际 %d 次", store.calls)
	}
}

// 未实现 EnsureSuperThread 的 store 回 501，不 panic。
func TestGetSuperNotImplemented(t *testing.T) {
	bus := NewEventBus()
	srv := NewServer(newFakeStore(bus), bus, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/super")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("未启用 Super 应回 501,实际 %d", resp.StatusCode)
	}
}
