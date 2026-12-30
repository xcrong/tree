package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestStreamSendsThreadIDHeader 三协议一致：ThreadID 非空带 x-thread-id（原样 th_ ID，Tree 自用），
// SessionID 非空带网关认的会话头 x-session-affinity / session_id（magpie、OpenCode 系、pi/omp 口径）
// 并在各自协议的会话键上落同一个值（responses: prompt_cache_key；anthropic: metadata.user_id）；
// 空则对应的头与体键都不带。同Thread各轮固定靠调用方填同一对标识；此处只锁头与体的口径。
func TestStreamSendsThreadIDHeader(t *testing.T) {
	var gotHeader http.Header
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		gotBody = map[string]any{}
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
	}))
	defer srv.Close()

	provs := []struct {
		name string
		p    Provider
	}{
		{"chat", NewChatProvider(srv.URL, "m", "k", srv.Client())},
		{"responses", NewResponsesProvider(srv.URL, "m", "k", srv.Client())},
		{"anthropic", NewAnthropicProvider(srv.URL, "m", "k", srv.Client())},
	}
	sessionHeaders := []string{"x-thread-id", "x-session-affinity", "session_id"}
	const wantSession = "eae1fa39ea511c12ae86ea21"
	for _, tc := range provs {
		req := baseReq()
		req.ThreadID = "th_42"
		req.SessionID = wantSession
		if _, err := tc.p.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("%s stream 失败: %v", tc.name, err)
		}
		// x-thread-id 是原样 th_ ID（Tree 自用）；两个会话头与协议会话键是派生会话标识（不外发 th_ ID）。
		if v := gotHeader.Get("x-thread-id"); v != "th_42" {
			t.Fatalf("%s 应带 x-thread-id=th_42，实际 %q", tc.name, v)
		}
		for _, h := range sessionHeaders[1:] {
			if v := gotHeader.Get(h); v != wantSession {
				t.Fatalf("%s 应带 %s=%s（会话标识），实际 %q", tc.name, h, wantSession, v)
			}
		}
		switch tc.name {
		case "responses":
			if gotBody["prompt_cache_key"] != wantSession {
				t.Fatalf("responses 体应带 prompt_cache_key=%s，实际 %v", wantSession, gotBody["prompt_cache_key"])
			}
		case "anthropic":
			md, _ := gotBody["metadata"].(map[string]any)
			if md["user_id"] != wantSession {
				t.Fatalf("anthropic 体应带 metadata.user_id=%s，实际 %v", wantSession, gotBody["metadata"])
			}
		case "chat":
			// chat 没有文档化的会话键字段：不往体里塞，免得严格上游按未知参数 400。
			if _, has := gotBody["prompt_cache_key"]; has {
				t.Fatalf("chat 体不该带 prompt_cache_key：%v", gotBody["prompt_cache_key"])
			}
		}

		req.ThreadID = ""
		req.SessionID = ""
		if _, err := tc.p.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("%s stream（无标识）失败: %v", tc.name, err)
		}
		for _, h := range sessionHeaders {
			if v := gotHeader.Get(h); v != "" {
				t.Fatalf("%s 空标识不应带 %s，实际 %q", tc.name, h, v)
			}
		}
		for _, k := range []string{"prompt_cache_key", "metadata"} {
			if v, has := gotBody[k]; has {
				t.Fatalf("%s 空标识体不应带 %s，实际 %v", tc.name, k, v)
			}
		}
	}
}
