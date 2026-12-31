package transport

import (
	"fmt"
	"net/http"

	"github.com/xcrong/tree/internal/domain"
)

// http_super.go：GET /api/super —— ensure Super Tree 单例并回其 thread summary DTO
// （与 branch threads 列表项同形，kind:"super"、branchId:""）。
// 前端据此定位总管 Thread，再走既有 /api/threads/{id} 全量与 prompt/steer 通道对话。

// superEnsurer 是「幂等确保 Super 单例」能力：Engine 实现它；
// 内存桩未实现时回 501（仿 branchThreadCreator 的可选接口断言口径）。
type superEnsurer interface {
	EnsureSuperThread() (domain.Thread, error)
}

func (s *Server) getSuper(w http.ResponseWriter, r *http.Request) {
	ensurer, ok := s.eng.(superEnsurer)
	if !ok {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("Super Tree 未启用"))
		return
	}
	cur := s.snapshotCursor() // 先取游标再 ensure（新建时 thread.created 事件不漏）
	t, err := ensurer.EnsureSuperThread()
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeSnapshot(w, http.StatusOK, cur, toThreadSummary(t))
}
