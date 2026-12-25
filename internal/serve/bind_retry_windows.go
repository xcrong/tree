//go:build windows

package serve

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// isAddrInUse 同时认 Winsock WSAEADDRINUSE(10048) 与 stdlib 虚构的 syscall.EADDRINUSE：
// Windows 上 net.Listen 的底层 bind 返回的是前者，只比 syscall.EADDRINUSE 会漏判。
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.Errno(windows.WSAEADDRINUSE))
}
