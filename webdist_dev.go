//go:build !release

package webdist

import "io/fs"

// EmbeddedDist 返回内嵌的前端 dist。dev 空实现恒 nil：未构建 web/dist
// 时后端走磁盘挂载或提示页，`go run` 不被 embed 卡住。
func EmbeddedDist() fs.FS { return nil }
