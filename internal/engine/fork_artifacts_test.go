package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// draftImageIDs 从分叉草稿（Doc JSON）里按序取 image 节点引用的附件 ID。
func draftImageIDs(t *testing.T, draft string) []string {
	t.Helper()
	var doc struct {
		Content []struct {
			Type  string `json:"type"`
			Attrs struct {
				AttID string `json:"attId"`
			} `json:"attrs"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(draft), &doc); err != nil {
		t.Fatalf("草稿非合法 JSON: %v draft=%q", err, draft)
	}
	var ids []string
	for _, n := range doc.Content {
		if n.Type == "image" {
			ids = append(ids, n.Attrs.AttID)
		}
	}
	return ids
}

func forkTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.White, color.Black})
	img.SetColorIndex(0, 0, 1)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode 失败: %v", err)
	}
	return buf.Bytes()
}

// TestForkThreadCopiesReferencedArchiveAndAttachments 锁定分叉产物契约：
// 源 Thread 前缀引用的版本化归档与分叉点 user 消息（进草稿）引用的 image 附件在分叉后必须完整可读，
// 使新 Thread 能无错构造模型请求（归档视图）与装回带图草稿。
func TestForkThreadCopiesReferencedArchiveAndAttachments(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	e.SetProviderResolver(func(_, _ string) (providers.Provider, error) { return &stubText{text: "ok"}, nil })
	ctx := context.Background()

	src := e.CreateThreadWithProviderEffort(ctx, "源", nil, "p1", "m1", "")
	archive := domain.BuildCompactArchive(strings.Repeat("archived-history-line\n", 600), 0, "local")
	archiveName, _, err := domain.SaveCompactArchive(dir, src.ID, archive)
	if err != nil {
		t.Fatalf("SaveCompactArchive 失败: %v", err)
	}
	attData := forkTinyPNG(t)
	attID, err := domain.SaveAttachment(dir, src.ID, "image/png", attData)
	if err != nil {
		t.Fatalf("SaveAttachment 失败: %v", err)
	}

	e.mu.Lock()
	thr := e.threads[src.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "compact",
			Compact: &domain.CompactInfo{
				Mode: "local", ArchivePath: archiveName, Version: domain.CompactArchiveVersion,
				Frames: len(archive.Frames),
			}}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "image", Name: attID, Args: "image/png"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	e.saveThreadLocked(thr)
	e.mu.Unlock()

	forked, err := e.ForkThread(ctx, src.ID, 2)
	if err != nil {
		t.Fatalf("ForkThread 失败: %v", err)
	}
	e.mu.Lock()
	gotArchive, aerr := e.loadArchiveLocked(forked.ID, forked.Messages[0].Blocks[0].Compact.ArchivePath)
	gotMsgs := append([]domain.Message(nil), e.threads[forked.ID].Messages...)
	e.mu.Unlock()
	if aerr != nil {
		t.Fatalf("分叉后归档不可读: %v", aerr)
	}
	if gotArchive.SourceSHA256 != archive.SourceSHA256 {
		t.Fatalf("分叉后归档内容不一致: %q != %q", gotArchive.SourceSHA256, archive.SourceSHA256)
	}
	// 分叉点 user 消息（带图）不进历史，图附件引用进草稿的 image 节点（attId 重写为新 Thread 侧 ID）。
	if len(gotMsgs) != 2 {
		t.Fatalf("分叉历史应只含分叉点之前 2 条消息: %+v", gotMsgs)
	}
	imgIDs := draftImageIDs(t, forked.Draft)
	if len(imgIDs) != 1 || imgIDs[0] == "" || imgIDs[0] == attID {
		t.Fatalf("草稿应引用重写后的新附件 ID: %v（源 %q）", imgIDs, attID)
	}
	gotAtt, gotMime, err := domain.OpenAttachment(dir, forked.ID, imgIDs[0])
	if err != nil {
		t.Fatalf("分叉后附件不可读: %v", err)
	}
	if gotMime != "image/png" || !bytes.Equal(gotAtt, attData) {
		t.Fatalf("分叉后附件内容不一致: mime=%q len=%d", gotMime, len(gotAtt))
	}

	// 端到端：新 Thread 构造模型请求须含归档展开视图（带图那条还没发，在草稿里）。
	req, err := e.buildReqErr(forked.ID)
	if err != nil {
		t.Fatalf("分叉后构造模型请求失败: %v", err)
	}
	hasArchiveView := false
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "text" && strings.Contains(b.Text, "[Local history archive v1:") {
				hasArchiveView = true
			}
		}
	}
	if !hasArchiveView {
		t.Fatalf("分叉请求缺归档视图: %+v", req.Messages)
	}

	// 源 Thread 的引用保持原样，不被分叉改写。
	srcCur, ok := e.GetThread(src.ID)
	if !ok || srcCur.Messages[0].Blocks[0].Compact.ArchivePath != archiveName || srcCur.Messages[2].Blocks[0].Name != attID {
		t.Fatalf("分叉改写了源 Thread 引用: %+v", srcCur.Messages)
	}
}

// TestForkThreadArtifactDedupeAndContinuation 锁定去重与分叉后续压缩链路：
// 多个归档、同一附件被多处引用时各只复制一份且引用全部重写；
// 分叉后继续压缩按新 Thread ID 能读到最新累计归档。
func TestForkThreadArtifactDedupeAndContinuation(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	src := e.CreateThread(ctx, "源", nil)

	a1 := domain.BuildCompactArchive(strings.Repeat("first-archive\n", 600), 0, "local")
	a2 := domain.BuildCompactArchive(strings.Repeat("second-archive\n", 600), 0, "local")
	name1, _, err := domain.SaveCompactArchive(dir, src.ID, a1)
	if err != nil {
		t.Fatalf("SaveCompactArchive 1 失败: %v", err)
	}
	name2, _, err := domain.SaveCompactArchive(dir, src.ID, a2)
	if err != nil {
		t.Fatalf("SaveCompactArchive 2 失败: %v", err)
	}
	attData := forkTinyPNG(t)
	attID, err := domain.SaveAttachment(dir, src.ID, "image/png", attData)
	if err != nil {
		t.Fatalf("SaveAttachment 失败: %v", err)
	}

	e.mu.Lock()
	thr := e.threads[src.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "compact",
			Compact: &domain.CompactInfo{Mode: "local", ArchivePath: name1, Version: domain.CompactArchiveVersion}}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "image", Name: attID, Args: "image/png"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "compact",
			Compact: &domain.CompactInfo{Mode: "local", ArchivePath: name2, Version: domain.CompactArchiveVersion}}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "image", Name: attID, Args: "image/png"}}},
	}
	e.saveThreadLocked(thr)
	e.mu.Unlock()

	forked, err := e.ForkThread(ctx, src.ID, 3)
	if err != nil {
		t.Fatalf("ForkThread 失败: %v", err)
	}
	e.mu.Lock()
	m1, m2 := forked.Messages[0].Blocks[0].Compact.ArchivePath, forked.Messages[2].Blocks[0].Compact.ArchivePath
	got1, err1 := e.loadArchiveLocked(forked.ID, m1)
	got2, err2 := e.loadArchiveLocked(forked.ID, m2)
	forkMsgs := append([]domain.Message(nil), e.threads[forked.ID].Messages...)
	source, _, serr := e.buildArchiveSourceLocked(forked.ID, forkMsgs, 0, len(forkMsgs))
	e.mu.Unlock()
	if err1 != nil || err2 != nil {
		t.Fatalf("两份归档均应可读: err1=%v err2=%v", err1, err2)
	}
	if got1.SourceSHA256 != a1.SourceSHA256 || got2.SourceSHA256 != a2.SourceSHA256 {
		t.Fatalf("两份归档内容不匹配: %q / %q", got1.SourceSHA256, got2.SourceSHA256)
	}
	if m1 == name1 || m2 == name2 || m1 == m2 {
		t.Fatalf("归档引用应重写为各不相同的分叉副本: %q %q (源 %q %q)", m1, m2, name1, name2)
	}
	// 第二处引用在分叉点 user 消息里（进草稿）：与历史侧同源附件共用同一份复制。
	draftIDs := draftImageIDs(t, forked.Draft)
	if len(draftIDs) != 1 {
		t.Fatalf("草稿应含 1 个 image 节点: %v", draftIDs)
	}
	att1, att2 := forkMsgs[1].Blocks[0].Name, draftIDs[0]
	if att1 == "" || att1 != att2 || att1 == attID {
		t.Fatalf("重复附件应共享同一新 ID: %q %q (源 %q)", att1, att2, attID)
	}
	if raw, mime, err := domain.OpenAttachment(dir, forked.ID, att1); err != nil || mime != "image/png" || !bytes.Equal(raw, attData) {
		t.Fatalf("分叉附件应可读且内容一致: mime=%q err=%v", mime, err)
	}
	if serr != nil || !strings.HasPrefix(source, a2.Source) {
		t.Fatalf("分叉后继续压缩未继承最新归档源: err=%v len=%d", serr, len(source))
	}
}

// TestForkThreadMissingArtifactCleansUp 锁定失败原子性：源归档缺失时分叉显式失败，
// 不注册新 Thread，也不留下半复制的分叉目录。
func TestForkThreadMissingArtifactCleansUp(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	src := e.CreateThread(ctx, "源", nil)
	attID, err := domain.SaveAttachment(dir, src.ID, "image/png", forkTinyPNG(t))
	if err != nil {
		t.Fatalf("SaveAttachment 失败: %v", err)
	}
	e.mu.Lock()
	thr := e.threads[src.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "compact",
			Compact: &domain.CompactInfo{Mode: "local", ArchivePath: "compact-19700101T000000.000000000Z.json", Version: domain.CompactArchiveVersion}}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "image", Name: attID, Args: "image/png"}}},
	}
	e.saveThreadLocked(thr)
	expectID := fmt.Sprintf("th_%d", e.idSeq.Load()+1)
	e.mu.Unlock()

	if _, err := e.ForkThread(ctx, src.ID, 1); !errors.Is(err, errArchiveArtifact) {
		t.Fatalf("缺失归档的分叉应报 errArchiveArtifact，实际 %v", err)
	}
	e.mu.Lock()
	_, exists := e.threads[expectID]
	e.mu.Unlock()
	if exists {
		t.Fatalf("失败分叉不应注册新 Thread %s", expectID)
	}
	if _, err := os.Stat(filepath.Join(dir, expectID)); !os.IsNotExist(err) {
		t.Fatalf("失败分叉应清理产物目录 %s，实际 err=%v", expectID, err)
	}
}
