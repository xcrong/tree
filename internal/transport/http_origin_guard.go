package transport

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ---------- 浏览器来源圃栏 ----------
//
// 这个服务没有任何鉴权：谁连上谁就能读写工作区文件、起子进程、跑 git
// （工具跑在启动用户的 OS 权限上）。把它和“用户正看着的浏览器”隔开的唯一东西，
// 就是浏览器自己会带的同源信号，故所有路由（含静态与终端 WS 升级）统一过三道闸：
//
//  1. Sec-Fetch-Site: cross-site 直接拒——跨站请求不必再猜 Origin 是否被伪造。
//  2. 带了 Origin 就必须与请求自身的 scheme+Host 一致（Origin: null 直接拒）。
//     这条挡的是“别的网页用免预检的 simple request（text/plain + JSON 体）打 /api/*”。
//  3. Host 名白名单：只认 IP 字面量、localhost（含 *.localhost）与启动时显式信任的名字
//     （--trusted-host，反代域名用）。这条挡 DNS rebinding：攻击域名被改解析到 127.0.0.1 后，
//     Origin 与 Host 会“自洽”地都写成那个域名，第 2 条比出自洽所以拦不住。
//
// 第 3 条只在浏览器发起的请求上生效（带 Origin 或 Sec-Fetch-*）：本机脚本/CLI（curl、
// tree open、单测）没有同源模型也没有这些头，不靠 Host 白名单设限，否则反代与本地工具全被误伤。

// SetAllowRemote 记录启动时是否显式同意网络暴露（--allow-remote）。
// 与 SetTrustedHosts 同口径：Listen 前设一次，末期不改。
// 终端 WS 的 loopback 来源限制随之放开：REST/SSE/exec 工具早已同权，单独卡终端只会让直连的远程用户失能。
func (s *Server) SetAllowRemote(allow bool) { s.allowRemote = allow }

// SetTrustedHosts 声明“哪些域名归属本服务”（反代/自定义域名用）。
// 与 SetProviders/SetUpdater 同口径：Listen 前设一次，末期不改。
func (s *Server) SetTrustedHosts(names []string) {
	set := make(map[string]struct{}, len(names))
	for _, n := range names {
		n = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), "."))
		if n != "" {
			set[n] = struct{}{}
		}
	}
	s.trustedHosts = set
}

// guardOrigin 是包在整个 mux 外层的来源圃栏：静态资源、全部 /api/*、终端 WS 升级同样过闸
// （终端自己的 loopback 限制仍在 terminalTrustCheck 里，不重复）。
func (s *Server) guardOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.checkRequestOrigin(r); err != nil {
			writeErr(w, r, http.StatusForbidden, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) checkRequestOrigin(r *http.Request) error {
	secSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
	if strings.EqualFold(secSite, "cross-site") {
		return fmt.Errorf("拒绝跨站请求：本服务只接受同源页面与本机脚本调用")
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !originMatchesRequest(origin, r) {
		return fmt.Errorf("仅允许同源请求（Origin %s 与 Host %s 不一致）", origin, r.Host)
	}
	browser := origin != "" || secSite != "" || strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")) != ""
	if browser && !s.hostTrusted(r.Host) {
		return fmt.Errorf("Host %q 不是本机地址；经域名或反代访问请在启动时用 --trusted-host 声明", r.Host)
	}
	return nil
}

// originMatchesRequest 比 Origin 头与请求自身（scheme + Host）。
// 反代终止 TLS 后服务端看不到 TLS，靠 X-Forwarded-Proto 还原浏览器 Origin 的 scheme。
func originMatchesRequest(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false // 含 Origin: null（无 scheme/Host）
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = strings.ToLower(strings.TrimSpace(strings.Split(proto, ",")[0]))
	}
	return strings.EqualFold(u.Scheme, scheme) && strings.EqualFold(u.Host, r.Host)
}

// hostTrusted 判 r.Host 是不是“本服务自己的名字”：浏览器同源信号自洽时，
// 唯一能把 rebinding 域名拦下的就是这一步。
func (s *Server) hostTrusted(hostport string) bool {
	host := hostOnly(hostport)
	if host == "" {
		return false
	}
	// IP 字面量：rebinding 必须借域名才能改名解析，直写 IP 没有这个问题。
	if net.ParseIP(host) != nil {
		return true
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	_, ok := s.trustedHosts[h]
	return ok
}

// hostOnly 取 Host 头的名字部分（去端口、去 IPv6 括号）；无端口就原样返回。
func hostOnly(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
}
