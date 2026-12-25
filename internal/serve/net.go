package serve

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// 默认监听地址；--port 只换其中端口部分、不动 host（ta web/tray 与 desktop 共用）。
const (
	DefaultAddr = "127.0.0.1:3417"
	DefaultPort = 3417
)

// ResolveAddr 把 --addr/--port 合成最终监听地址。
// 规则：port 给了（非 0）覆盖 addr 的端口、保留 host；
// addr 只写 host（127.0.0.1、localhost、::1）时用 port，未给则用 DefaultPort。
func ResolveAddr(addr string, port int) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = DefaultAddr
	}
	if port < 0 || port > 65535 {
		return "", fmt.Errorf("--port %d 超出范围（0=未指定，1-65535 为有效端口）", port)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		// host-only 形态：127.0.0.1 / localhost / [::1] / ::1。
		if ip := net.ParseIP(addr); ip != nil {
			host = addr
		} else if strings.Contains(err.Error(), "missing port in address") {
			host = strings.TrimPrefix(strings.TrimSuffix(addr, "]"), "[")
		} else {
			return "", fmt.Errorf("解析 --addr %q 失败: %w", addr, err)
		}
	}
	desired := port
	if desired == 0 {
		if portStr == "" {
			desired = DefaultPort
		} else {
			n, perr := strconv.Atoi(portStr)
			if perr != nil || n < 0 || n > 65535 {
				return "", fmt.Errorf("--addr %q 的端口 %q 无效", addr, portStr)
			}
			desired = n
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(desired)), nil
}

// CheckLoopbackOnly：本服务无鉴权，监听非本机地址（":3417"、"0.0.0.0:3417"、LAN IP）
// 等于把读写文件/执行命令的能力向网络开放，必须是显式知情选择（--allow-remote）。
func CheckLoopbackOnly(listenAddr string, allowRemote bool) error {
	if allowRemote || IsLoopbackListen(listenAddr) {
		return nil
	}
	return fmt.Errorf("--addr %s 会监听非本机地址，而本服务没有任何鉴权（谁连上谁就能读写工作区文件、跑命令）。\n"+
		"确认要暴露请加 --allow-remote（并自行用防火墙/反代隔扇）；反代域名用 --trusted-host 声明", listenAddr)
}

// IsLoopbackListen 判监听地址是否只在本机：host 为空、0.0.0.0、:: 都是通配地址（不可）。
func IsLoopbackListen(listenAddr string) bool {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		host = listenAddr
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
