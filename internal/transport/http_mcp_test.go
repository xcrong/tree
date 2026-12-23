package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xcrong/tree/internal/mcp"
)

// stubMCP 是 HTTP 层 /api/mcp/servers 的状态桩（函数注入，无需实现接口）。
func stubMCP(statuses []mcp.ServerStatus) MCPStore {
	return func() []mcp.ServerStatus { return statuses }
}

// TestMCPServersContract 锁定 GET /api/mcp/servers 的逐字节 JSON 契约：
// 键名/omitempty/空数组与 null 的区分都不随下层 mcp.ServerStatus 改动而漂移。
func TestMCPServersContract(t *testing.T) {
	cases := []struct {
		name  string
		store MCPStore
		want  string
	}{
		{
			name:  "未启用",
			store: nil,
			want:  "{\"servers\":[]}\n",
		},
		{
			name:  "nil 快照",
			store: stubMCP(nil),
			want:  "{\"servers\":[]}\n",
		},
		{
			name: "全字段与空切片形态",
			store: stubMCP([]mcp.ServerStatus{
				{
					ID: "s1", URL: "http://localhost:1/mcp", Enabled: true, Connected: true,
					Tools: []mcp.ToolStatus{
						{RegisteredName: "mcp_s1_ping", RemoteName: "ping", Description: "ping tool", ReadOnly: true},
						{RegisteredName: "mcp_s1_write", RemoteName: "write", ReadOnly: false},
					},
				},
				{
					ID: "s2", URL: "http://localhost:2/mcp", Enabled: true, Connected: false,
					Error: "dial timeout", Tools: []mcp.ToolStatus{},
				},
				{
					ID: "s3", URL: "http://localhost:3/mcp", Enabled: false,
				},
			},
			),
			want: `{"servers":[{"id":"s1","url":"http://localhost:1/mcp","enabled":true,"connected":true,"tools":[{"registeredName":"mcp_s1_ping","remoteName":"ping","description":"ping tool","readOnly":true},{"registeredName":"mcp_s1_write","remoteName":"write","readOnly":false}]},{"id":"s2","url":"http://localhost:2/mcp","enabled":true,"connected":false,"error":"dial timeout","tools":[]},{"id":"s3","url":"http://localhost:3/mcp","enabled":false,"connected":false,"tools":null}]}` + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer()
			srv.SetMCP(tc.store)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mcp/servers", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Body.String(); got != tc.want {
				t.Fatalf("body mismatch:\n got: %s\nwant: %s", got, tc.want)
			}
		})
	}
}
