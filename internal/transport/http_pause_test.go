package transport

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// PauseThread/ResumeThread 是 fakeStore 满足 ThreadStore 的最小桩（http_test.go 已近 1000 行红线，单独成文件）。
func (f *fakeStore) PauseThread(threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		if t.Status == domain.StatusArchived || t.Status != domain.StatusRunning {
			return fmt.Errorf("Thread %s 未在运行，不能暂停%w", threadID, ErrConflict)
		}
		t.Status = domain.StatusPaused
		return nil
	}
	if s, ok := f.subs[threadID]; ok {
		if s.Status == domain.StatusArchived || s.Status != domain.StatusRunning {
			return fmt.Errorf("SubThread %s 未在运行，不能暂停%w", threadID, ErrConflict)
		}
		s.Status = domain.StatusPaused
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

func (f *fakeStore) ResumeThread(threadID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.threads[threadID]; ok {
		if t.Status != domain.StatusPaused && t.Status != domain.StatusSuspended {
			return fmt.Errorf("Thread %s 状态为 %s，不能恢复%w", threadID, t.Status, ErrConflict)
		}
		t.Status = domain.StatusRunning
		return nil
	}
	if s, ok := f.subs[threadID]; ok {
		if s.Status != domain.StatusPaused && s.Status != domain.StatusSuspended {
			return fmt.Errorf("SubThread %s 状态为 %s，不能恢复%w", threadID, s.Status, ErrConflict)
		}
		s.Status = domain.StatusRunning
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

// POST /api/threads/{id}/pause|resume：200 切换状态，冲突 409，不存在 404。
func TestHTTPPauseAndResumeRoutes(t *testing.T) {
	srv, fake, _ := newTestServer()
	rec := postJSON(t, srv, "/api/threads/th_404/pause", `{}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
	}
	_, thID := newBranchThread(t, srv)
	rec = postJSON(t, srv, "/api/threads/"+thID+"/pause", `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("非 running 暂停应 409，实际 %d", rec.Code)
	}
	fake.mu.Lock()
	fake.threads[thID].Status = domain.StatusRunning
	fake.mu.Unlock()
	rec = postJSON(t, srv, "/api/threads/"+thID+"/pause", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("暂停应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := fake.GetThread(thID); got.Status != domain.StatusPaused {
		t.Fatalf("暂停后状态应为 paused，实际 %s", got.Status)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/resume", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("恢复应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := fake.GetThread(thID); got.Status != domain.StatusRunning {
		t.Fatalf("恢复后状态应为 running，实际 %s", got.Status)
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/resume", `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("running 恢复应 409，实际 %d", rec.Code)
	}
}
