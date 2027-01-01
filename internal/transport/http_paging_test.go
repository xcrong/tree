package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func pagingMsgs() []domain.Message {
	u := func() domain.Message {
		return domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}}
	}
	a := func() domain.Message {
		return domain.Message{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a"}}}
	}
	compact := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact"}}}
	// 轮1: u a | 轮2: u compact a | 轮3: u a
	return []domain.Message{u(), a(), u(), compact, a(), u(), a()}
}

func TestMessagePagingWindows(t *testing.T) {
	msgs := pagingMsgs()
	if got := roundStarts(msgs); len(got) != 3 || got[0] != 0 || got[1] != 2 || got[2] != 5 {
		t.Fatalf("roundStarts=%v，期望 [0 2 5]（compact 不切段）", got)
	}
	tail := tailPage(msgs, 2)
	if tail.from != 2 || tail.to != len(msgs) {
		t.Fatalf("tailPage(2)=%+v，期望 from=2 to=%d", tail, len(msgs))
	}
	if got := tailPage(msgs, 99); got.from != 0 {
		t.Fatalf("tailPage(99).from=%d，期望 0", got.from)
	}
	before := beforePage(msgs, tail.from, 1)
	if before.from != 0 || before.to != 2 {
		t.Fatalf("beforePage(2,1)=%+v，期望 from=0 to=2", before)
	}
	before2 := beforePage(msgs, 5, 1)
	if before2.from != 2 || before2.to != 5 {
		t.Fatalf("beforePage(5,1)=%+v，期望 from=2 to=5", before2)
	}
	dto := toThreadPaged(domain.Thread{Messages: msgs}, tail)
	if dto.MessagesFrom != 2 || !dto.HasMoreBefore || len(dto.Messages) != 5 || dto.MessageCount != len(msgs) {
		t.Fatalf("分页 DTO 偏移/计数不对: from=%d hasMore=%v len=%d count=%d", dto.MessagesFrom, dto.HasMoreBefore, len(dto.Messages), dto.MessageCount)
	}
}

func TestHTTPGetThreadPagingBadParams(t *testing.T) {
	srv, _, _ := newTestServer()
	for _, path := range []string{
		"/api/threads/th_x?tailRounds=0",
		"/api/threads/th_x?tailRounds=abc",
		"/api/threads/th_x?before=-1&rounds=15",
		"/api/threads/th_x?before=10",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应 400，实际 %d", path, rec.Code)
		}
	}
}

func TestMessagePagingWakeRoundsNotCounted(t *testing.T) {
	u := func() domain.Message {
		return domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}}
	}
	a := func() domain.Message {
		return domain.Message{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a"}}}
	}
	done := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "done", Name: "th_1", Text: "回报"}}}
	// Super 形态：真对话 2 轮，中间夹多条 done 唤醒轮。
	msgs := []domain.Message{u(), a(), done, a(), done, a(), u(), a(), done, a()}
	if got := roundStarts(msgs); len(got) != 2 || got[0] != 0 || got[1] != 6 {
		t.Fatalf("roundStarts=%v，期望 [0 6]（done 唤醒不计轮）", got)
	}
	if tail := tailPage(msgs, 1); tail.from != 6 {
		t.Fatalf("tailPage(1).from=%d，期望 6（最近 1 真轮）", tail.from)
	}
	if tail := tailPage(msgs, 15); tail.from != 0 {
		t.Fatalf("tailPage(15).from=%d，期望 0（真轮不足 15 全量）", tail.from)
	}
}
