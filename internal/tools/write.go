package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
)

// withFileMutationQueues 按绝对路径串行化同一文件的写操作；不同文件并行。
// 每项操作先原子登记自己涉及的全部路径，再等这些路径上此前登记的操作完成，
// 与 pi 的 withFileMutationQueues 同口径（含 readCandidates 多拼写交叉时不会出现死锁/乱序）。
var (
	mutationMu        sync.Mutex
	fileMutationQueue = map[string]chan struct{}{}
)

func mutationQueueKey(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	// 软链指向同一文件时共用队列；目标不存在时退到词法路径（与 pi realpath 口径一致）。
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if readPathIsWindows {
		abs = strings.ToLower(abs)
	}
	return abs
}

func withFileMutationQueues(paths []string, fn func() error) error {
	keys := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		k := mutationQueueKey(p)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	mutationMu.Lock()
	var waits []chan struct{}
	done := make(chan struct{})
	for _, k := range keys {
		if prev, ok := fileMutationQueue[k]; ok {
			waits = append(waits, prev)
		}
		fileMutationQueue[k] = done
	}
	mutationMu.Unlock()
	for _, w := range waits {
		<-w
	}
	defer func() {
		mutationMu.Lock()
		for _, k := range keys {
			if fileMutationQueue[k] == done {
				delete(fileMutationQueue, k)
			}
		}
		mutationMu.Unlock()
		close(done)
	}()
	return fn()
}

func aborted(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return fmt.Errorf("Operation aborted")
	}
	return nil
}

// runWrite 对齐 pi write.ts：resolveToCwd 口径、mkdir -p、输出入参 path 原文、取消即 Operation aborted。
func runWrite(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), p, content string) (Result, error) {
	if err := aborted(ctx); err != nil {
		return Result{IsErr: true}, err
	}
	abs, err := resolveFor(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	var oldContent string
	existed := false
	err = withFileMutationQueues([]string{abs}, func() error {
		// 覆盖前在队列内读旧内容回 diff：模型不用回读确认写对没有（Oppi 实测回读率差一倍）。
		if raw, rerr := os.ReadFile(abs); rerr == nil {
			oldContent, existed = string(raw), true
		}
		// 不在 ctx 取消事件里直接报错：那会先放开队列，而磁盘写可能仍在收尾。
		// 每个 await 之后检查，语义一致且队列锁持有到操作结束。
		if err := aborted(ctx); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := aborted(ctx); err != nil {
			return err
		}
		// 原子写（tmp+fsync+rename）：写一半崩溃/取消不会留下截断文件。
		// 上面的 MkdirAll 保留为取消检查点（先建目录再复核 ctx），filewrite 侧同权限重复建无害。
		if err := filewrite.WriteAtomicMode(abs, []byte(content), 0o644, 0o755); err != nil {
			return err
		}
		return aborted(ctx)
	})
	if err != nil {
		return Result{IsErr: true}, err
	}
	return Result{Output: formatWriteOutput(p, oldContent, content, existed)}, nil
}

// formatWriteOutput 回报字节/行数；新建明说新建，覆盖回 diff（大文件只报数不回 diff，防上下文爆炸）。
func formatWriteOutput(p, oldContent, content string, existed bool) string {
	lines := CountOutputLines(content)
	if !existed {
		return fmt.Sprintf("Successfully wrote to %s (new file, %d bytes, %d lines)", p, len(content), lines)
	}
	head := fmt.Sprintf("Successfully wrote to %s (overwrote existing file, %d bytes, %d lines; was %d bytes)", p, len(content), lines, len(oldContent))
	if oldContent == content {
		return head + "\nContent unchanged."
	}
	const writeDiffMaxBytes = 256 << 10
	if len(oldContent) > writeDiffMaxBytes || len(content) > writeDiffMaxBytes {
		return head + "\nDiff omitted: file too large."
	}
	ediff := generateEditDiff(p, oldContent, content, []textReplacement{{matchIndex: 0, matchLength: len(oldContent), newText: content}}, editDefaultContextLines)
	diff := ediff.diff
	const writeDiffMaxChars = 8000
	if len(diff) > writeDiffMaxChars {
		diff = diff[:writeDiffMaxChars] + "\n...[diff truncated]"
	}
	return head + "\nDiff:\n" + diff
}
