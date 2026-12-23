package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// sseFrame 是一帧 SSE（test 阅读器把连续的 id/event/data 行合成一帧，注释行丢弃）。
type sseFrame struct {
	id    string
	event string // 空=默认 message 事件
	data  string
}

// sseConn 是测试用 SSE 连接：后台 goroutine 不断拆帧写到 frames，测试带超时取帧。
type sseConn struct {
	frames chan sseFrame
	cancel context.CancelFunc
	done   chan struct{}
}

// dialSSE 连上 /api/events；hdr 可带 Last-Event-ID，query 可带 since=<epoch>-<seq>。
func dialSSE(t *testing.T, baseURL, query string, hdr map[string]string) *sseConn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	u := baseURL + "/api/events"
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("SSE 建连失败: %d %s", resp.StatusCode, body)
	}
	c := &sseConn{frames: make(chan sseFrame, 64), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		var cur sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur != (sseFrame{}) {
					select {
					case c.frames <- cur:
					case <-ctx.Done():
						return
					}
					cur = sseFrame{}
				}
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	t.Cleanup(c.close)
	return c
}

func (c *sseConn) close() {
	c.cancel()
	<-c.done
}

// next 取下一帧（超时=挂死，直接失败）。
func (c *sseConn) next(t *testing.T) sseFrame {
	t.Helper()
	select {
	case f := <-c.frames:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("SSE 5s 内没收到帧")
	}
	return sseFrame{}
}

// decodeEvent 把业务帧的 data 解成 map（并断言帧是默认 message 事件）。
func decodeEvent(t *testing.T, f sseFrame) map[string]any {
	t.Helper()
	if f.event != "" {
		t.Fatalf("业务事件应是默认 message 事件，实际具名 event=%q", f.event)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(f.data), &ev); err != nil {
		t.Fatalf("事件 data 非 JSON: %q: %v", f.data, err)
	}
	return ev
}

// 断线续传：重连带 Last-Event-ID，能收到断线期间漏掉的事件，而不是从当前 head 开始。
// 同时锁定帧格式（id: <epoch>-<seq> + 业务事件仍是默认 message）。
func TestHTTPEventsResumesFromLastEventID(t *testing.T) {
	srv, _, bus := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close) // 后注册的 dialSSE 清理先跑：SSE 连接关了 ts.Close 才不卡

	// 断线前：客户端已收到前两条（游标 = 第二条）。
	bus.Publish(Event{Type: EventTurnStarted, ThreadID: "th_1", Rev: 1, BaseRev: 0})
	bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1", Rev: 2, BaseRev: 1})
	last := bus.Head()
	// 断线期间发生两条。
	bus.Publish(Event{Type: EventToolStarted, ThreadID: "th_1", Rev: 3, BaseRev: 2})
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_1", Rev: 4, BaseRev: 3})

	c := dialSSE(t, ts.URL, "", map[string]string{"Last-Event-ID": formatCursor(last)})
	f := c.next(t)
	if f.id != formatCursor(Cursor{Epoch: last.Epoch, Seq: last.Seq + 1}) {
		t.Fatalf("续传首帧的 id 应紧接断线游标，实际 %q（last=%s）", f.id, formatCursor(last))
	}
	ev := decodeEvent(t, f)
	if ev["type"] != "thread.tool_started" || ev["threadId"] != "th_1" {
		t.Fatalf("续传首帧应是断线期间的第一条事件: %v", ev)
	}
	f2 := c.next(t)
	ev2 := decodeEvent(t, f2)
	if ev2["type"] != "thread.completed" {
		t.Fatalf("续传应持续到断线期间的最后一条: %v", ev2)
	}
	// 信封透传：seq/epoch 与 bus 对齐，rev/baseRev 原样落进 JSON（前端 rev 守卫读它们）。
	if ev2["seq"] != float64(last.Seq+2) || ev2["epoch"] != bus.Epoch() || ev2["v"] != float64(1) {
		t.Fatalf("信封字段不对: %v", ev2)
	}
	if ev2["rev"] != float64(4) || ev2["baseRev"] != float64(3) {
		t.Fatalf("rev/baseRev 未透传: %v", ev2)
	}
	if f2.id != formatCursor(Cursor{Epoch: bus.Epoch(), Seq: last.Seq + 2}) {
		t.Fatalf("帧 id 应为 <epoch>-<seq>: %q", f2.id)
	}

	// 续传后继续实时：新事件照老规矩推。
	bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1", Rev: 5, BaseRev: 4})
	if ev3 := decodeEvent(t, c.next(t)); ev3["rev"] != float64(5) {
		t.Fatalf("实时帧不对: %v", ev3)
	}
}

// 游标不可续传时先收到一帧具名 event: resync，随后继续实时推送（不断连接）。
func TestHTTPEventsResyncOnUnresumableCursor(t *testing.T) {
	t.Run("epoch 不匹配", func(t *testing.T) {
		srv, _, bus := newTestServer()
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		// 客户端带着上一次运行的旧 epoch 重连（服务端重启过）：不能拿旧游标编造续传。
		c := dialSSE(t, ts.URL, "", map[string]string{"Last-Event-ID": "deadbeefdeadbeef-7"})
		f := c.next(t)
		if f.event != "resync" {
			t.Fatalf("epoch 不匹配应先收到 resync 帧，实际 event=%q data=%s", f.event, f.data)
		}
		var rf resyncFrame
		if err := json.Unmarshal([]byte(f.data), &rf); err != nil {
			t.Fatal(err)
		}
		if rf.Reason != "epoch" {
			t.Fatalf("reason 应为 epoch，实际 %q", rf.Reason)
		}
		if rf.Cursor != formatCursor(bus.Head()) {
			t.Fatalf("resync 游标应是当前 head：%q vs %q", rf.Cursor, formatCursor(bus.Head()))
		}
		// resync 之后徒常推实时事件（连接未断）。
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_2", Rev: 1})
		if ev := decodeEvent(t, c.next(t)); ev["type"] != "thread.task_updated" {
			t.Fatalf("resync 后应继续推实时事件: %v", ev)
		}
	})

	t.Run("游标被窗口淘汰（since 查询参数）", func(t *testing.T) {
		srv, _, bus := newTestServer()
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_seed"}) // 先造一条真实非零游标（epoch-0 是零值，按 unknown 分类）
		old := bus.Head()
		for i := 0; i < 4097; i++ { // 超过回放窗口容量，old 后面的开头几条被汰掉
			bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_fill"})
		}
		c := dialSSE(t, ts.URL, "since="+formatCursor(old), nil)
		f := c.next(t)
		if f.event != "resync" {
			t.Fatalf("被窗口汰汰的游标应先收到 resync 帧，实际 event=%q data=%s", f.event, f.data)
		}
		var rf resyncFrame
		if err := json.Unmarshal([]byte(f.data), &rf); err != nil {
			t.Fatal(err)
		}
		if rf.Reason != "evicted" {
			t.Fatalf("reason 应为 evicted，实际 %q", rf.Reason)
		}
		if rf.Cursor != formatCursor(bus.Head()) {
			t.Fatalf("resync 游标应是当前 head：%q vs %q", rf.Cursor, formatCursor(bus.Head()))
		}
	})

	t.Run("坏游标按零值处理", func(t *testing.T) {
		srv, _, bus := newTestServer()
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		c := dialSSE(t, ts.URL, "since=not-a-cursor", nil)
		f := c.next(t)
		if f.event != "resync" {
			t.Fatalf("坏游标应按零值（不可续传），实际 event=%q data=%s", f.event, f.data)
		}
		var rf resyncFrame
		if err := json.Unmarshal([]byte(f.data), &rf); err != nil {
			t.Fatal(err)
		}
		if rf.Reason != "unknown" {
			t.Fatalf("零值游标的 reason 应为 unknown，实际 %q", rf.Reason)
		}
		if rf.Cursor != formatCursor(bus.Head()) {
			t.Fatalf("resync 游标应是当前 head：%q vs %q", rf.Cursor, formatCursor(bus.Head()))
		}
	})
}

// 事件 JSON 的信封字段：v 恒有值、seq/epoch 恒有值、rev/baseRev 有值才落键（commandId 已删）。
func TestEventDTOEnvelope(t *testing.T) {
	bus := NewEventBus()
	sub, _ := bus.SubscribeSince(Cursor{})
	defer sub.Close()
	bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1", Rev: 5, BaseRev: 4})
	bus.Publish(Event{Type: EventBranchDeleted, BranchID: "br_1"}) // 非持久事件：rev/baseRev 缺省

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	toMap := func() map[string]any {
		ev, gap, ok := sub.Next(ctx)
		if !ok || gap {
			t.Fatalf("Next 未拿到事件: ok=%v gap=%v", ok, gap)
		}
		raw, err := json.Marshal(fromEvent(ev))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	m := toMap()
	if m["v"] != float64(1) || m["seq"] != float64(1) || m["epoch"] != bus.Epoch() {
		t.Fatalf("信封字段不对: %v", m)
	}
	if m["rev"] != float64(5) || m["baseRev"] != float64(4) {
		t.Fatalf("rev/baseRev 未透传: %v", m)
	}
	m2 := toMap()
	for _, k := range []string{"rev", "baseRev"} {
		if _, ok := m2[k]; ok {
			t.Fatalf("缺省字段 %s 不应落键: %v", k, m2)
		}
	}
}

// 快照响应的游标头：四个快照端点都带 X-Event-Cursor，且游标能在 /api/events 当 since 用。
func TestSnapshotCursorHeader(t *testing.T) {
	srv, _, bus := newTestServer()
	h := srv.Handler()
	rec := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	var branch map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	brID, _ := branch["id"].(string)
	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t1"}`)
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	for _, path := range []string{
		"/api/branches",
		"/api/branches/" + brID,
		"/api/branches/" + brID + "/threads",
		"/api/threads/" + thID,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s 应 200，实际 %d %s", path, rec.Code, rec.Body.String())
		}
		cur := rec.Header().Get("X-Event-Cursor")
		if cur != formatCursor(bus.Head()) {
			t.Fatalf("GET %s 的 X-Event-Cursor 应为当前 head（%s），实际 %q", path, formatCursor(bus.Head()), cur)
		}
	}
	// 快照里的 rev 字段：建 Thread 时还 0（engine 自己维护），但键必须恒在（前端 rev 守卫读它）。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["rev"]; !ok {
		t.Fatalf("Thread 快照缺 rev 字段: %s", rec.Body.String())
	}
}
