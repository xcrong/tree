package engine

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/tools"
)

type failingCodemodeSpillWriter struct {
	*os.File
	syncErr  error
	closeErr error
}

func (f *failingCodemodeSpillWriter) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.File.Sync()
}

func (f *failingCodemodeSpillWriter) Close() error {
	_ = f.File.Close()
	return f.closeErr
}

// Sync/Close 失败后 spill 文件可能不完整，codemode 结果不得再带 full output 路径。
func TestCodemodeCollectorSpillSyncCloseFailure(t *testing.T) {
	orig := openCodemodeSpillFn
	t.Cleanup(func() { openCodemodeSpillFn = orig })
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
			openCodemodeSpillFn = func(dir, callID string) (codemodeSpillWriter, string, error) {
				f, p, err := tools.OpenSpillFile(dir, callID)
				if err != nil {
					return nil, "", err
				}
				path = p
				return &failingCodemodeSpillWriter{File: f, syncErr: tc.syncErr, closeErr: tc.closeErr}, p, nil
			}
			col := newCodemodeCollector(t.TempDir(), "call-1")
			col.add(strings.Repeat("a", codemodeMaxOutputBytes/2))
			col.add(strings.Repeat("b", codemodeMaxOutputBytes/2))
			out := col.output()
			hasPath := strings.Contains(out, "full output: ")
			if hasPath != tc.wantPath {
				t.Fatalf("full output 路径出现与否不符：want=%v got=%v, out tail=%q", tc.wantPath, hasPath, out[len(out)-min(len(out), 200):])
			}
			if col.spilled() != tc.wantPath {
				t.Fatalf("spilled 标记不符：want=%v got=%v", tc.wantPath, col.spilled())
			}
			if !strings.Contains(out, "codemode output truncated") {
				t.Fatalf("截断预览应保留: %q", out[len(out)-min(len(out), 200):])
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
