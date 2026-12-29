//go:build unix

package transport

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// terminalTrustCheck 在 websocket.Accept 之前拦住跨站与非本机升级：三项任一不过直接 HTTP 拒绝。
// allowRemote 是启动时的 --allow-remote 知情同意：开了网络暴露，终端与 REST/SSE/exec 同权，不再按来源地址卡。
func terminalTrustCheck(r *http.Request, allowRemote bool) error {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return fmt.Errorf("拒绝跨站请求访问终端")
	}
	if origin := r.Header.Get("Origin"); origin != "" && !originMatchesRequest(origin, r) {
		return fmt.Errorf("终端仅允许同源访问")
	}
	// 反代时 RemoteAddr 是代理地址而非真实客户端：本机反代会把外网请求伪装成 loopback，
	// 围栏挡不住它们，只能靠上面的同源头兜底，故终端仍不能当成有鉴权的接口。
	if allowRemote {
		return nil
	}
	if !terminalRemoteAllowed(r.RemoteAddr) {
		return fmt.Errorf("终端仅允许本机访问（远程访问请在启动时加 --allow-remote）")
	}
	return nil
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
