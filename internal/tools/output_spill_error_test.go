package tools

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

type failingSpillWriter struct {
	*os.File
	syncErr  error
	closeErr error
}

func (f *failingSpillWriter) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.File.Sync()
}

func (f *failingSpillWriter) Close() error {
	_ = f.File.Close()
	return f.closeErr
}

// Sync/Close 失败后 spill 文件可能不完整，结果不得再以 full output 路径回给模型。
func TestExecOutputWriterSpillSyncCloseFailure(t *testing.T) {
	orig := openSpillFn
	t.Cleanup(func() { openSpillFn = orig })
	cases := []struct {
		name     string
		syncErr  error
		closeErr error
		wantPath bool
	}{
		{name: "baseline", wantPath: true},
		{name: "sync失败", syncErr: errors.New("sync: disk full")},
		{name: "close失败", closeErr: errors.New("close: io error")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			openSpillFn = func(dir, callID string) (spillWriter, string, error) {
				f, p, err := OpenSpillFile(dir, callID)
				if err != nil {
					return nil, "", err
				}
				path = p
				return &failingSpillWriter{File: f, syncErr: tc.syncErr, closeErr: tc.closeErr}, p, nil
			}
			ctx := WithSpillTarget(context.Background(), t.TempDir(), "call-1")
			w := newExecOutputWriter(ctx)
			_, _ = w.WriteString(strings.Repeat("a", ToolOutputMaxBytes+1024) + "\nTAIL_MARKER\n")
			out := w.finish()
			hasPath := strings.Contains(out, spillNoteTag)
			if hasPath != tc.wantPath {
				t.Fatalf("full output 路径出现与否不符：want=%v got=%v, out tail=%q", tc.wantPath, hasPath, out[len(out)-min(len(out), 200):])
			}
			if w.spilled() != tc.wantPath {
				t.Fatalf("Spilled 标记不符：want=%v got=%v", tc.wantPath, w.spilled())
			}
			if !strings.Contains(out, "TAIL_MARKER") {
				t.Fatalf("预览应保留尾部标记: %q", out[len(out)-min(len(out), 200):])
			}
			if !tc.wantPath {
				if !strings.Contains(out, "[full output could not be saved]") {
					t.Fatalf("落盘失败应显式标记: %q", out[len(out)-min(len(out), 200):])
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("不完整 spill 文件应被清理: path=%q statErr=%v", path, err)
				}
			}
		})
	}
}
