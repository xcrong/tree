package domain

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// 附件核心单测：存取 round-trip + 越权 ../ 拒绝 + 超限拒绝 + 级联删 + jsonl 仅引用。
func TestSaveOpenAttachment(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	threadID := "th_1"

	// 存取：png round-trip。
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02, 0x03}
	attID, err := SaveAttachment(dir, threadID, "image/png", png)
	if err != nil {
		t.Fatalf("SaveAttachment png 失败: %v", err)
	}
	if !strings.HasPrefix(attID, "att_") || !strings.HasSuffix(attID, ".png") {
		t.Fatalf("attID 形状错误 %q", attID)
	}
	got, mime, err := OpenAttachment(dir, threadID, attID)
	if err != nil {
		t.Fatalf("OpenAttachment 失败: %v", err)
	}
	if mime != "image/png" || string(got) != string(png) {
		t.Fatalf("回放不一致 mime=%q len=%d", mime, len(got))
	}
	// jpeg/webp 扩展名口径。
	jpgID, err := SaveAttachment(dir, threadID, "image/jpeg", []byte{0xff, 0xd8, 0xff})
	if err != nil || !strings.HasSuffix(jpgID, ".jpg") {
		t.Fatalf("jpeg 口径错误 id=%q err=%v", jpgID, err)
	}
	if _, m, err := OpenAttachment(dir, threadID, jpgID); err != nil || m != "image/jpeg" {
		t.Fatalf("jpeg 回放错误 mime=%q err=%v", m, err)
	}
	webpID, err := SaveAttachment(dir, threadID, "image/webp", []byte{0x52, 0x49, 0x46, 0x46})
	if err != nil || !strings.HasSuffix(webpID, ".webp") {
		t.Fatalf("webp 口径错误 id=%q err=%v", webpID, err)
	}
	// 非法 mime 拒绝。
	if _, err := SaveAttachment(dir, threadID, "image/bmp", []byte{1}); err == nil {
		t.Fatalf("非法 mime 应拒绝")
	}
	// 权限口径：目录 0700、文件 0600（Windows 无 Unix mode 位，功能不断言）。
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(attachmentDir(dir, threadID)); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("附件目录权限错误: %+v %v", fi, err)
		}
		if fi, err := os.Stat(filepath.Join(attachmentDir(dir, threadID), attID)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("附件文件权限错误: %+v %v", fi, err)
		}
	}
	// 越权 ../ 拒绝：threadID 与 attID 双向。
	for _, badThread := range []string{"", "../evil", "th_../1", "th_1/../../etc", "evil"} {
		if _, err := SaveAttachment(dir, badThread, "image/png", png); err == nil {
			t.Fatalf("非法 threadID %q 应拒绝（Save）", badThread)
		}
		if _, _, err := OpenAttachment(dir, badThread, attID); err == nil {
			t.Fatalf("非法 threadID %q 应拒绝（Open）", badThread)
		}
	}
	for _, badAtt := range []string{"", "../../etc/passwd", "att_../x.png", "att_a/b.png", "att_a\\b.png", "evil.png", "att_ABC.png", "att_x.bmp", "att_.png"} {
		if _, _, err := OpenAttachment(dir, threadID, badAtt); err == nil {
			t.Fatalf("非法 attID %q 应拒绝", badAtt)
		}
	}
	// 单文件超限拒绝（5MB+1）。
	big := make([]byte, MaxAttachmentBytes+1)
	if _, err := SaveAttachment(dir, threadID, "image/png", big); err == nil {
		t.Fatalf("单文件超限应拒绝")
	}
	big = nil
	// 单 thread 总量超限拒绝：稀疏预填 48MB（Truncate 不占真实 IO），再存 3MB 应超 50MB。
	adir := attachmentDir(dir, threadID)
	if err := ensureThreadsDir(adir); err != nil {
		t.Fatalf("建附件目录失败: %v", err)
	}
	fill, err := os.OpenFile(filepath.Join(adir, "att_fill0000000000.png"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("预填文件建失败: %v", err)
	}
	if err := fill.Truncate(48 * 1024 * 1024); err != nil {
		fill.Close()
		t.Fatalf("预填 Truncate 失败: %v", err)
	}
	fill.Close()
	if _, err := SaveAttachment(dir, threadID, "image/png", make([]byte, 3*1024*1024)); err == nil {
		t.Fatalf("总量超限应拒绝")
	}
	if err := os.Remove(filepath.Join(adir, "att_fill0000000000.png")); err != nil {
		t.Fatalf("预填清理失败: %v", err)
	}
	// jsonl 只存引用：image 块落消息流，原文无 base64。
	imgMsg := Message{Role: "user", Blocks: []Block{{Kind: "image", Name: attID, Args: "image/png", Text: "alt 文案"}}}
	if err := AppendThreadMessages(dir, threadID, []Message{imgMsg}); err != nil {
		t.Fatalf("AppendThreadMessages 失败: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(threadDir(dir, threadID), "thread.jsonl"))
	if err != nil {
		t.Fatalf("读 thread.jsonl 失败: %v", err)
	}
	if !strings.Contains(string(raw), attID) {
		t.Fatalf("jsonl 缺引用 %q", attID)
	}
	if strings.Contains(string(raw), base64.StdEncoding.EncodeToString(png)) {
		t.Fatalf("jsonl 不应含 base64 本体")
	}
	// 级联删：DeleteThreadDir 后 attachments 一起没。
	if err := DeleteThreadDir(dir, threadID); err != nil {
		t.Fatalf("DeleteThreadDir 失败: %v", err)
	}
	if _, err := os.Stat(threadDir(dir, threadID)); !os.IsNotExist(err) {
		t.Fatalf("级联删后目录应消失: %v", err)
	}
}

// 缺陷 2 复现：并发上传时「算配额 + 落盘」是 check-then-act，
// N 个并发 5MB 上传可同时通过检查，把 50MB/Thread 配额突破。
func TestSaveAttachmentConcurrentQuota(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "threads")
	const threadID = "th_quota"
	// 每个附件顶格 5MB；预填小文件先占 4000 字节，配额内恰好再放 9 个。
	const n = 16
	const preFiles = 4000
	maxFit := int((MaxThreadAttachmentsBytes - preFiles) / MaxAttachmentBytes)
	// 预填一批小文件把「算配额」的目录扫描拉长到毫秒级，
	// 让并发调用在第一个 5MB 写完前全部进入检查（锁住 check-then-act 窗口，不靠调度运气）。
	adir := attachmentDir(dir, threadID)
	if err := ensureThreadsDir(adir); err != nil {
		t.Fatalf("建附件目录失败: %v", err)
	}
	for i := 0; i < preFiles; i++ {
		name := filepath.Join(adir, fmt.Sprintf("att_pre%04d.png", i))
		if err := os.WriteFile(name, []byte{1}, 0o600); err != nil {
			t.Fatalf("预填小文件失败: %v", err)
		}
	}
	data := make([]byte, MaxAttachmentBytes) // 只读共享，各 goroutine 不写它
	start := make(chan struct{})
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := SaveAttachment(dir, threadID, "image/png", data)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	ok, failed := 0, 0
	var firstErr error
	for err := range errs {
		if err == nil {
			ok++
		} else {
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	t.Logf("并发 %d 个 5MB 附件：成功 %d、拒绝 %d（首个错：%v）", n, ok, failed, firstErr)
	if failed == 0 {
		t.Fatalf("并发 %d 个 5MB 附件全部通过配额检查，无一被拒", n)
	}
	if ok != maxFit {
		t.Fatalf("成功落盘 %d 个，配额恰好只允许 %d 个", ok, maxFit)
	}
	total, err := threadAttachmentsSize(attachmentDir(dir, threadID), threadID)
	if err != nil {
		t.Fatalf("统计落盘总量失败: %v", err)
	}
	if total > MaxThreadAttachmentsBytes {
		t.Fatalf("落盘总量 %d 超过配额 %d", total, MaxThreadAttachmentsBytes)
	}
}
