//go:build !unix

package transport

import (
	"fmt"
	"net/http"
)

// terminal 在非 Unix 平台不可用（PTY 依赖 unix openpty）：统一 501，前端按不可用处理。
func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("当前平台不支持内置终端"))
}

// terminalInstances 在非 unix 只是占位，让 Server.term 字段跨平台可编译。
type terminalInstances struct{}

// terminalTrustCheck 在非 unix 没有升级入口可守（terminal 恒 501），保个符号让跨平台编译干净。
func terminalTrustCheck(*http.Request, bool) error { return nil }

func (s *Server) initTerminal() { s.term = &terminalInstances{} }

// closeTerminal 非 unix 平台终端恒不可用，无终端可关。
func (s *Server) closeTerminal() {}
