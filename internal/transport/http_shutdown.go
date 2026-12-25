package transport

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"time"
)

const shutdownTokenHeader = "X-Tree-Shutdown-Token"

// postShutdown 是后台模式的优雅停入口：token 空=未启用（404），token 不匹配 401，
// 先回 200 再异步触发关闭（避免 Shutdown 关掉监听掐断响应）。
// 只验 token 不验来源 IP：凭据是 0600 pidfile 里的 128-bit 随机串（同 UID 本来就能控制本机），
// 而 --allow-remote 绑具体 LAN IP 时 loopback 来源根本不存在，按来源卡会把自己的 ta stop 拒掉。
func (s *Server) postShutdown(w http.ResponseWriter, r *http.Request) {
	if s.shutdownToken == "" {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("接口不存在"))
		return
	}
	provided := r.Header.Get(shutdownTokenHeader)
	if subtle.ConstantTimeCompare([]byte(provided), []byte(s.shutdownToken)) != 1 {
		writeErr(w, r, http.StatusUnauthorized, fmt.Errorf("未授权"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	// 稍等一拍让响应写回客户端，再走与 SIGTERM 相同的 Shutdown 路径。
	go func() {
		time.Sleep(150 * time.Millisecond)
		if s.onShutdown != nil {
			s.onShutdown()
		}
	}()
}
