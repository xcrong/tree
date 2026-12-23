package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/xcrong/tree/internal/domain"
)

// TestIsTransportErrOnlineErrors 锁离线判定缺陷：TLS/重定向/协议错误虽同属 *url.Error，
// 但服务实际可达，不能回退本地直写（会与运行中服务的内存状态和 Branch 序号分叉）。
func TestIsTransportErrOnlineErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"tls 证书校验失败", &url.Error{Op: "Get", URL: "https://127.0.0.1", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}},
		{"tls 未知证书机构", &url.Error{Op: "Get", URL: "https://127.0.0.1", Err: x509.UnknownAuthorityError{}}},
		{"重定向过多", &url.Error{Op: "Get", URL: "http://127.0.0.1", Err: errors.New("stopped after 10 redirects")}},
		{"协议错误", &url.Error{Op: "Get", URL: "https://127.0.0.1", Err: errors.New("http: server gave HTTP response to HTTPS client")}},
		{"普通 HTTP 错误不是 *url.Error", errors.New("服务返回 HTTP 500")},
	}
	for _, c := range cases {
		if isTransportErr(c.err) {
			t.Errorf("%s: 误判为离线（不应直写本地存储）", c.name)
		}
	}
}

// TestIsTransportErrConnectionErrors 守真正的离线回退入口不被误伤。
func TestIsTransportErrConnectionErrors(t *testing.T) {
	connRefused := &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	cases := []struct {
		name string
		err  error
	}{
		{"连接拒绝", &url.Error{Op: "Get", URL: "http://127.0.0.1:3417", Err: connRefused}},
		{"域名不存在", &url.Error{Op: "Get", URL: "http://nope", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}}},
		{"超时", &url.Error{Op: "Get", URL: "http://127.0.0.1:3417", Err: context.DeadlineExceeded}},
	}
	for _, c := range cases {
		if !isTransportErr(c.err) {
			t.Errorf("%s: 应判为离线（服务连不上）", c.name)
		}
	}
}

// TestRunOpenTLSFailureDoesNotWriteOffline 端到端锁缺陷：服务可达，但跳转到未受信任的
// HTTPS 地址导致证书校验失败时，runOpen 必须走在线错误路径，不能写本地 Branch 存储。
func TestRunOpenTLSFailureDoesNotWriteOffline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	defer tlsSrv.Close()
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, tlsSrv.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirectSrv.Close()

	ws := t.TempDir()
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var out strings.Builder
	cmd.SetOut(&out)

	err := runOpen(cmd, ws, openOptions{addr: strings.TrimPrefix(redirectSrv.URL, "http://"), name: "TLS-Case"})
	if err == nil {
		t.Fatal("TLS 证书错误不应成功（不能回退本地直写）")
	}
	if !strings.Contains(err.Error(), "查询 tree 服务") {
		t.Fatalf("应返回在线路径错误，实际: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(domain.ThreadsDir(), "br_1.json")); !os.IsNotExist(statErr) {
		t.Fatalf("TLS 错误时不应写本地 Branch 存储，stat err=%v", statErr)
	}
}
