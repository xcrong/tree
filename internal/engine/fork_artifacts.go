package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/domain"
)

// forkArtifactsLocked 把新 Thread 消息前缀引用的版本化压缩归档与 image 附件复制到新 Thread
// 的落盘目录，并就地改写克隆块里的引用（CompactInfo.ArchivePath / image.Name）。
// 归档按原名去重、附件按同源 ID 去重；同一前缀里多次引用同一产物只复制一份。
// 调用方须持有 e.mu，且 dstID 尚未注册/落盘；失败时清理已复制产物，不留孤儿目录。
func (e *Engine) forkArtifactsLocked(srcID, dstID string, msgs []domain.Message) ([]domain.Message, error) {
	if e.storeDir == "" {
		// 无落盘（headless）：memArchives 全局按名索引，附件不落盘，无需复制。
		return msgs, nil
	}
	archives := map[string]string{}
	atts := map[string]string{}
	fail := func(err error) ([]domain.Message, error) {
		// 清理本次分叉新建的 <storeDir>/<dstID> 目录（含已复制的归档与附件）。
		if derr := domain.DeleteThreadDir(e.storeDir, dstID); derr != nil {
			return nil, fmt.Errorf("%w（清理分叉产物失败: %v）", err, derr)
		}
		return nil, err
	}
	for i := range msgs {
		for j := range msgs[i].Blocks {
			b := &msgs[i].Blocks[j]
			if b.Kind == "compact" && b.Compact != nil && b.Compact.ArchivePath != "" {
				newPath, ok := archives[b.Compact.ArchivePath]
				if !ok {
					a, err := e.loadArchiveLocked(srcID, b.Compact.ArchivePath)
					if err != nil {
						return fail(fmt.Errorf("分叉复制归档 %s 失败: %w", b.Compact.ArchivePath, err))
					}
					newPath, _, err = domain.SaveCompactArchive(e.storeDir, dstID, a)
					if err != nil {
						return fail(fmt.Errorf("分叉保存归档 %s 失败: %w", b.Compact.ArchivePath, err))
					}
					archives[b.Compact.ArchivePath] = newPath
				}
				b.Compact.ArchivePath = newPath
			}
			if b.Kind == "image" && b.Name != "" {
				newID, ok := atts[b.Name]
				if !ok {
					raw, mime, err := domain.OpenAttachment(e.storeDir, srcID, b.Name)
					if err != nil {
						return fail(fmt.Errorf("分叉复制附件 %s 失败: %w", b.Name, err))
					}
					newID, err = domain.SaveAttachment(e.storeDir, dstID, mime, raw)
					if err != nil {
						return fail(fmt.Errorf("分叉保存附件 %s 失败: %w", b.Name, err))
					}
					atts[b.Name] = newID
				}
				b.Name = newID
			}
		}
	}
	return msgs, nil
}
