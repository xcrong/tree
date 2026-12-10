//go:build unix

package transport

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// terminalTrustCheck 在 websocket.Accept 之前拦住跨站与非本机升级：三项任一不过直接 HTTP 拒绝。
func terminalTrustCheck(r *http.Request) error {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return fmt.Errorf("拒绝跨站请求访问终端")
	}
	if origin := r.Header.Get("Origin"); origin != "" && !terminalOriginMatches(origin, r) {
		return fmt.Errorf("终端仅允许同源访问")
	}
	// 反代时 RemoteAddr 是代理地址而非真实客户端：本机反代会把外网请求伪装成 loopback，
	// 围栏挡不住它们，只能靠上面的同源头兜底，故终端仍不能当成有鉴权的接口。
	if !terminalRemoteAllowed(r.RemoteAddr) {
		return fmt.Errorf("终端仅允许本机访问")
	}
	return nil
}

func terminalOriginMatches(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		// 反代终止 TLS 后服务端看不到 TLS，靠它还原浏览器 Origin 的 scheme。
		scheme = strings.ToLower(strings.TrimSpace(strings.Split(proto, ",")[0]))
	}
	return strings.EqualFold(u.Scheme, scheme) && strings.EqualFold(u.Host, r.Host)
}

func terminalRemoteAllowed(remoteAddr string) bool {
	if ip := net.ParseIP(remoteAddr); ip != nil {
		return ip.IsLoopback()
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip.IsLoopback()
		}
		return false
	}
	// unix socket 的 RemoteAddr 是路径或 @abstract，无端口可拆；不走 TCP 按本机放行。
	return strings.HasPrefix(remoteAddr, "/") || strings.HasPrefix(remoteAddr, "@")
}
