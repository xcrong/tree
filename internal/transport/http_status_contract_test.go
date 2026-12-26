package transport

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
)

// 校验类错误默认 400，冲突/不存在由生产者包裹哨兵定 409/404：
// statusFor 不再按中文文案子串判码，改文案不会翻状态码。
func TestStatusForValidationVsConflict(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片"), http.StatusBadRequest},
		{fmt.Errorf("工作区 Path 须指向已存在的目录：%q: no such file or directory", filepath.Join(t.TempDir(), "missing")), http.StatusBadRequest},
		{fmt.Errorf("工作区 0 Path 须为绝对路径"), http.StatusBadRequest},
		{fmt.Errorf("未知供应商种类 chat-x"), http.StatusBadRequest},
		{fmt.Errorf("供应商 a 已存在"), http.StatusBadRequest}, // 无哨兵不再隐式 409
		{fmt.Errorf("供应商 a 重复"), http.StatusBadRequest},  // 无哨兵不再隐式 409
		{fmt.Errorf("供应商 a 已存在: %w", ErrConflict), http.StatusConflict},
		{fmt.Errorf("至少保留一个供应商，删空拒绝: %w: %w", ErrProviderInUse, ErrConflict), http.StatusConflict},
		{fmt.Errorf("当前供应商 a 不可删: %w: %w", ErrProviderInUse, ErrConflict), http.StatusConflict},
		{fmt.Errorf("供应商 a 重复%w", ErrConflict), http.StatusConflict},
		{fmt.Errorf("Thread th_1 正在跑，稍后重试%w", ErrConflict), http.StatusConflict},
		{fmt.Errorf("Thread th_1 已归档，取消归档后可发%w", ErrConflict), http.StatusConflict},
		{fmt.Errorf("Thread th_1 不存在%w", ErrNotFound), http.StatusNotFound},
		{fmt.Errorf("Thread th_1 读取失败：状态库大字段载入出错（bad json），稍后重试%w", ErrStorage), http.StatusServiceUnavailable},
		{fmt.Errorf("Thread th_1 读取失败：消息流载入出错（EISDIR），稍后重试%w", ErrStorage), http.StatusServiceUnavailable},
		{fmt.Errorf("%w a", ErrUnknownProvider), http.StatusNotFound},
	} {
		if got := statusFor(tc.err); got != tc.want {
			t.Errorf("statusFor(%q)=%d, want %d", tc.err, got, tc.want)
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
