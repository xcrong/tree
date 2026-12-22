//go:build unix

package tools

import "syscall"

// POSIX access(2) 权限位（Go 的 syscall 在 macOS 未导出 R_OK/W_OK）。
const (
	posixR_OK = 4
	posixW_OK = 2
)

func checkFileAccess(abs string) error {
	return syscall.Access(abs, posixR_OK|posixW_OK)
}
