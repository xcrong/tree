// Package session 附件落盘：~/.local/share/tree/threads/<th_ID>/attachments/。
// image 块只存引用（Name=attID，Args=mime，Text=alt），二进制本体落 attachments/ 下单文件，
// thread.jsonl 里永不出现 base64。DeleteThreadDir 靠 RemoveAll 整目录级联删，零改兼容。
package session

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 附件配额：单文件 5MB，单 thread 总量 50MB，超限拒绝写入。
const (
	MaxAttachmentBytes        = 5 * 1024 * 1024
	MaxThreadAttachmentsBytes = 50 * 1024 * 1024
)

// mime 白名单：扩展名按 mime 定，filenameHint 仅提示不参与定名（防逃逸）。
func attachmentExt(mime string) (string, error) {
	switch mime {
	case "image/png":
		return ".png", nil
	case "image/jpeg":
		return ".jpg", nil
	case "image/webp":
		return ".webp", nil
	default:
		return "", fmt.Errorf("附件 mime 非法 %q，仅支持 image/png,image/jpeg,image/webp", mime)
	}
}

// mimeFromExt 按附件扩展名回 mime（OpenAttachment 出口口径）。
func mimeFromExt(ext string) (string, error) {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png", nil
	case ".jpg", ".jpeg":
		return "image/jpeg", nil
	case ".webp":
		return "image/webp", nil
	default:
		return "", fmt.Errorf("附件扩展名非法 %q", ext)
	}
}

// validAttachmentID 校验附件 ID：拒空/超长/路径逃逸，必须 att_ 前缀 + 白名单扩展。
// 随机段只允许 [a-z0-9]（与 SaveAttachment 生成口径一致），从根上拒 ../ 与分隔符。
func validAttachmentID(id string) error {
	if id == "" {
		return fmt.Errorf("附件 ID 为空")
	}
	if len(id) > 128 {
		return fmt.Errorf("附件 ID 过长 %q", id)
	}
	if !strings.HasPrefix(id, "att_") {
		return fmt.Errorf("附件 ID 非法 %q，必须 att_ 前缀", id)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("附件 ID 非法 %q", id)
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("附件 ID 非法 %q", id)
	}
	ext := filepath.Ext(id)
	if _, err := mimeFromExt(ext); err != nil {
		return err
	}
	base := strings.TrimSuffix(id, ext)
	rest := strings.TrimPrefix(base, "att_")
	if rest == "" {
		return fmt.Errorf("附件 ID 非法 %q，随机段为空", id)
	}
	for _, r := range rest {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return fmt.Errorf("附件 ID 非法 %q，随机段只允许小写字母数字", id)
		}
	}
	return nil
}

// attachmentDir 返回该会话的附件目录：storeDir/<th_ID>/attachments。
// 调用方须先过 validThreadID/validAttachmentID，Join 本身不做校验。
func attachmentDir(dir, id string) string {
	return filepath.Join(threadDir(dir, id), "attachments")
}

// randomLower 生成 n 位随机小写字母数字（crypto/rand，失败回 error）。
func randomLower(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b = make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("附件随机段生成失败: %w", err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// threadAttachmentsSize 累加 attachments/ 下全部常规文件大小（总量配额口径）。
// 目录不存在视为 0（nil,nil 不报错）；读目录失败返回 error。
func threadAttachmentsSize(adir, threadID string) (int64, error) {
	entries, err := os.ReadDir(adir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("会话 %s 附件目录读失败: %w", threadID, err)
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			return 0, fmt.Errorf("会话 %s 附件状态检查失败: %w", threadID, ierr)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		total += info.Size()
	}
	return total, nil
}

// SaveAttachment 存单个附件：attID=att_+16 位随机小写+按 mime 白名单的扩展名。
// 目录 0700、文件 0600（复用 ensureThreadsDir/atomicWriteFile 口径：tmp+rename 原子写）。
// 单文件超 5MB、单 thread 总量超 50MB 均拒绝；threadID/attID 双校验防 ../ 逃逸。
// filenameHint 仅保留签名兼容，不参与定名与校验。
func SaveAttachment(dir, threadID, filenameHint, mime string, data []byte) (string, error) {
	_ = filenameHint
	if dir == "" {
		return "", fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(threadID); err != nil {
		return "", err
	}
	ext, err := attachmentExt(mime)
	if err != nil {
		return "", err
	}
	if len(data) > MaxAttachmentBytes {
		return "", fmt.Errorf("会话 %s 附件过大（%d 字节，上限 %d）", threadID, len(data), MaxAttachmentBytes)
	}
	adir := attachmentDir(dir, threadID)
	used, err := threadAttachmentsSize(adir, threadID)
	if err != nil {
		return "", err
	}
	if used+int64(len(data)) > MaxThreadAttachmentsBytes {
		return "", fmt.Errorf("会话 %s 附件总量超限（已用 %d + 本次 %d，上限 %d）", threadID, used, len(data), MaxThreadAttachmentsBytes)
	}
	// 随机段碰撞极低，仍循环一次防同名覆盖（撞名即重抽，不覆盖已有文件）。
	for i := 0; i < 3; i++ {
		lower, rerr := randomLower(16)
		if rerr != nil {
			return "", rerr
		}
		attID := "att_" + lower + ext
		if serr := validAttachmentID(attID); serr != nil {
			return "", serr
		}
		if _, serr := os.Stat(filepath.Join(adir, attID)); serr == nil {
			continue
		}
		if werr := atomicWriteFile(adir, attID, data, threadID); werr != nil {
			return "", werr
		}
		return attID, nil
	}
	return "", fmt.Errorf("会话 %s 附件随机名碰撞，请重试", threadID)
}

// OpenAttachment 读单个附件：返回本体 + 按扩展名回的 mime。
// threadID 与 attID 双校验，拒 ../ 逃逸；文件缺失/扩展名非法均报错。
func OpenAttachment(dir, threadID, attID string) ([]byte, string, error) {
	if dir == "" {
		return nil, "", fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(threadID); err != nil {
		return nil, "", err
	}
	if err := validAttachmentID(attID); err != nil {
		return nil, "", err
	}
	mime, err := mimeFromExt(filepath.Ext(attID))
	if err != nil {
		return nil, "", err
	}
	raw, err := os.ReadFile(filepath.Join(attachmentDir(dir, threadID), attID))
	if err != nil {
		return nil, "", fmt.Errorf("会话 %s 附件 %s 读失败: %w", threadID, attID, err)
	}
	return raw, mime, nil
}
