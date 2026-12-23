package transport

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
)

// 校验类错误默认 400，冲突类 409：statusFor 不得靠「已存在」「至少」等宽泛子串混判，
// 否则改一句校验文案就会翻状态码（见 loop.go 空块 / branches.go 目录不存在）。
func TestStatusForValidationVsConflict(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want int
	}{
		{"消息为空：至少一段非空文本或一个合法附件图片", http.StatusBadRequest},
		{fmt.Sprintf("工作区 Path 须指向已存在的目录：%q: no such file or directory", filepath.Join(t.TempDir(), "missing")), http.StatusBadRequest},
		{"工作区 0 Path 须为绝对路径", http.StatusBadRequest},
		{"供应商 a 已存在", http.StatusConflict},
		{"至少保留一个供应商，删空拒绝", http.StatusConflict},
		{"当前供应商 a 不可删", http.StatusConflict},
		{"供应商 a 重复", http.StatusConflict},
		{"Thread th_1 正在跑，稍后重试", http.StatusConflict},
		{"Thread th_1 已归档，取消归档后可发", http.StatusConflict},
		{"Thread th_1 不存在", http.StatusNotFound},
	} {
		if got := statusFor(fmt.Errorf("%s", tc.msg)); got != tc.want {
			t.Errorf("statusFor(%q)=%d, want %d", tc.msg, got, tc.want)
		}
	}
}

// HTTP 边界验收：建 Branch 目录不存在与 prompt 空块都应 400（而非误命中 409）。
func TestHTTPValidationErrorsReturn400(t *testing.T) {
	srv, _, _ := newTestServer()
	rec := postJSON(t, srv, "/api/branches", fmt.Sprintf(`{"path":%q}`, filepath.Join(t.TempDir(), "missing")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("建 Branch 目录不存在应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	_, thID := newBranchThread(t, srv)
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"   "}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("prompt 空块应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 已归档仍 409（冲突口径不回退）。
	rec = postJSON(t, srv, "/api/threads/"+thID+"/archive", `{"archived":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("归档应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"hi"}]}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("已归档后 prompt 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
}
