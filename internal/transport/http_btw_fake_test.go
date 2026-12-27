package transport

import (
	"fmt"

	"github.com/xcrong/tree/internal/domain"
)

// /btw 侧问三个 ThreadStore 方法的 fakeStore 桩：供 HTTP 层既有测试满足接口，无装饰性单测。
func (f *fakeStore) ListBtw(threadID string) ([]domain.BtwRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; !ok {
		if _, ok2 := f.subs[threadID]; !ok2 {
			return nil, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
		}
	}
	if f.storeDir == "" {
		return []domain.BtwRecord{}, nil
	}
	recs, err := domain.LoadBtwRecords(f.storeDir, threadID)
	if err != nil {
		return nil, err
	}
	if recs == nil {
		recs = []domain.BtwRecord{}
	}
	return recs, nil
}

func (f *fakeStore) AskBtw(threadID, _ string, _ string) (domain.BtwRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; !ok {
		if _, ok2 := f.subs[threadID]; !ok2 {
			return domain.BtwRecord{}, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
		}
	}
	return domain.BtwRecord{}, fmt.Errorf("fakeStore 不跑侧问模型调用")
}

func (f *fakeStore) CancelBtw(threadID, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.threads[threadID]; !ok {
		if _, ok2 := f.subs[threadID]; !ok2 {
			return false, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
		}
	}
	return false, nil
}
