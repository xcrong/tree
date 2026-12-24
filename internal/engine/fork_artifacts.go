package engine

import (
	"fmt"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// forkArtifactsLocked 把新 Thread 消息前缀与被分叉 user 消息（进输入草稿，不入历史）引用的
// 版本化压缩归档与 image 附件（含 toolresult 图片附件引用）复制到新 Thread 的落盘目录，并就地改写克隆块里的引用
// （CompactInfo.ArchivePath / image.Name）。
// 归档按原名去重、附件按同源 ID 去重；多次引用同一产物只复制一份（前缀与草稿共用同一份去重表）。
// 草稿里只有 image 附件的引用有下游消费（forkDraftDoc 只认 text/quote/image），其余块不复制不校验，
// 免得草稿里被丢弃的块（如 compact）因源产物缺失把整次分叉拖失败。
// 调用方须持有 e.mu，且 dstID 尚未注册/落盘；失败时清理已复制产物，不留孤儿目录。
func (e *Engine) forkArtifactsLocked(srcID, dstID string, msgs []domain.Message, draft []domain.Block) ([]domain.Message, []domain.Block, error) {
	if e.storeDir == "" {
		// 无落盘（headless）：memArchives 全局按名索引，附件不落盘，无需复制。
		return msgs, draft, nil
	}
	archives := map[string]string{}
	atts := map[string]string{}
	fail := func(err error) ([]domain.Message, []domain.Block, error) {
		// 清理本次分叉新建的 <storeDir>/<dstID> 目录（含已复制的归档与附件）。
		if derr := domain.DeleteThreadDir(e.storeDir, dstID); derr != nil {
			return nil, nil, fmt.Errorf("%w（清理分叉产物失败: %v）", err, derr)
		}
		return nil, nil, err
	}
	copyArchive := func(name string) (string, error) {
		newPath, ok := archives[name]
		if ok {
			return newPath, nil
		}
		a, err := e.loadArchiveLocked(srcID, name)
		if err != nil {
			return "", fmt.Errorf("分叉复制归档 %s 失败: %w", name, err)
		}
		newPath, _, err = domain.SaveCompactArchive(e.storeDir, dstID, a)
		if err != nil {
			return "", fmt.Errorf("分叉保存归档 %s 失败: %w", name, err)
		}
		archives[name] = newPath
		return newPath, nil
	}
	copyAttachment := func(id string) (string, error) {
		newID, ok := atts[id]
		if ok {
			return newID, nil
		}
		raw, mime, err := domain.OpenAttachment(e.storeDir, srcID, id)
		if err != nil {
			return "", fmt.Errorf("分叉复制附件 %s 失败: %w", id, err)
		}
		newID, err = domain.SaveAttachment(e.storeDir, dstID, mime, raw)
		if err != nil {
			return "", fmt.Errorf("分叉保存附件 %s 失败: %w", id, err)
		}
		atts[id] = newID
		return newID, nil
	}
	remap := func(blocks []domain.Block, draftOnly bool) error {
		for j := range blocks {
			b := &blocks[j]
			if !draftOnly && b.Kind == "compact" && b.Compact != nil && b.Compact.ArchivePath != "" {
				newPath, err := copyArchive(b.Compact.ArchivePath)
				if err != nil {
					return err
				}
				b.Compact.ArchivePath = newPath
			}
			isAttachmentRef := b.Kind == "image" || (b.Kind == "toolresult" && strings.HasPrefix(b.Name, "att_"))
			if isAttachmentRef && b.Name != "" {
				newID, err := copyAttachment(b.Name)
				if err != nil {
					return err
				}
				b.Name = newID
			}
		}
		return nil
	}
	for i := range msgs {
		if err := remap(msgs[i].Blocks, false); err != nil {
			return fail(err)
		}
	}
	if err := remap(draft, true); err != nil {
		return fail(err)
	}
	return msgs, draft, nil
}
