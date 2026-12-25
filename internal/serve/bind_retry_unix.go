//go:build !windows

package serve

import (
	"errors"
	"syscall"
)

// isAddrInUse 判 *net.OpError 链里是否为 EADDRINUSE。
func isAddrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
