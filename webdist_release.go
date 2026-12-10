//go:build release

package webdist

import (
	"embed"
	"io/fs"
)

// distFS 烤入前端构建产物：release 打包前须先在 web/ 跑 `bun run build`
// 产出 web/dist，否则此处编译直接失败（embed 匹配不到文件即报错，
// 正好卡住“忘了构建前端就打 release 包”）。
//
//go:embed all:web/dist
var distFS embed.FS

// EmbeddedDist 返回以 dist 内容为根的 FS（index.html 在顶层），供 cmd
// 组装时经 transport.SetEmbeddedFS 注入；磁盘 web/dist 仍优先命中。
func EmbeddedDist() fs.FS {
	sub, err := fs.Sub(distFS, "web/dist")
	if err != nil {
		return nil
	}
	return sub
}
