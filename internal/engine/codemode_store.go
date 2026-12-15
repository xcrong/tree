package engine

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
	"github.com/xcrong/tree/internal/logging"
)

// codemode store 的落盘/迁移/克隆（store()/load() 的跨调用持久层），
// 从 codemode.go 按职责拆出（单文件 <1000 行）。
// codemodeStorePath 返回 store 落盘路径（<threadDir>/codemode/store.json）：
// 与 thread.jsonl 同属一个 Thread 目录，删除 Thread 时随 RemoveAll 级联清理。
func codemodeStorePath(storeDir, threadID string) string {
	dir, err := domain.ThreadCodemodeDir(storeDir, threadID)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "store.json")
}

// codemodeLegacyStorePath 保留旧扁平路径（storeDir/codemode_<threadID>.json）读取，
// 供升级后首次加载旧 store；新写入一律走 codemodeStorePath，提交成功后删除旧文件。
func codemodeLegacyStorePath(storeDir, threadID string) string {
	if storeDir == "" || threadID == "" || strings.ContainsAny(threadID, "/\\\x00") || strings.Contains(threadID, "..") {
		return ""
	}
	return filepath.Join(storeDir, "codemode_"+threadID+".json")
}

// migrateLegacyCodemodeStore 启动时把旧扁平 store 文件迁进 Thread 目录（懒迁移）：
// 新路径已存在则旧文件直接清掉；新路径缺失则 rename 旧文件过去，失败保留旧文件由读取兜底。
func migrateLegacyCodemodeStore(storeDir, threadID string) {
	newPath := codemodeStorePath(storeDir, threadID)
	oldPath := codemodeLegacyStorePath(storeDir, threadID)
	if newPath == "" || oldPath == "" {
		return
	}
	if _, err := os.Stat(oldPath); err != nil {
		return
	}
	if _, err := os.Stat(newPath); err == nil {
		_ = os.Remove(oldPath)
		return
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o700); err != nil {
		return
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		slog.Warn("codemode store 旧文件迁移失败，继续读旧路径", "thread", threadID, "err", logging.ErrText(err, 200))
	}
}

func cloneCodemodeValue(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

func cloneCodemodeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneCodemodeValue(v)
	}
	return out
}

// codestoreWorking 返回本次片段的 store 工作副本：内存有则克隆，无则从磁盘懒加载后克隆。
// 懒加载只尝试一次（codestoreLoaded 标记），坏文件只 warn 回空表，
// 因为 store 是辅助状态，读盘失败不该让整个Thread主流程陪葬。
func (e *Engine) codestoreWorking(threadID string) map[string]any {
	dir := e.StoreDir()
	e.codestoreMu.Lock()
	defer e.codestoreMu.Unlock()
	if e.codestores == nil {
		e.codestores = map[string]map[string]any{}
	}
	if e.codestoreLoaded == nil {
		e.codestoreLoaded = map[string]bool{}
	}
	if m, ok := e.codestores[threadID]; ok {
		return cloneCodemodeMap(m)
	}
	m := map[string]any{}
	if !e.codestoreLoaded[threadID] {
		e.codestoreLoaded[threadID] = true
		if p := codemodeStorePath(dir, threadID); p != "" {
			raw, err := os.ReadFile(p)
			if os.IsNotExist(err) {
				// 旧扁平文件兜底读一次；下次成功 store() 会写到新目录并删旧文件。
				if legacy := codemodeLegacyStorePath(dir, threadID); legacy != "" {
					raw, err = os.ReadFile(legacy)
				}
			}
			if err == nil {
				var disk map[string]any
				if uerr := json.Unmarshal(raw, &disk); uerr == nil && disk != nil {
					m = disk
				} else if uerr != nil {
					slog.Warn("codemode store 落盘损坏已忽略", "thread", threadID, "err", logging.ErrText(uerr, 200))
				}
			} else if !os.IsNotExist(err) {
				slog.Warn("codemode store 落盘读取失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
			}
		}
	}
	e.codestores[threadID] = m
	return cloneCodemodeMap(m)
}

// commitCodemodeStore 把成功片段的 store 工作副本提交进内存并 best-effort 落盘：
// 落盘失败只 warn 不回滚内存层（本次Thread内仍可见），下次成功调用会重写整文件自愈。
func (e *Engine) commitCodemodeStore(threadID string, working map[string]any) {
	dir := e.StoreDir()
	e.codestoreMu.Lock()
	if e.codestores == nil {
		e.codestores = map[string]map[string]any{}
	}
	if e.codestoreLoaded == nil {
		e.codestoreLoaded = map[string]bool{}
	}
	e.codestores[threadID] = cloneCodemodeMap(working)
	e.codestoreLoaded[threadID] = true
	e.codestoreMu.Unlock()
	p := codemodeStorePath(dir, threadID)
	if p == "" {
		return
	}
	raw, err := json.Marshal(working)
	if err != nil {
		slog.Warn("codemode store 编码失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
		return
	}
	// 与 internal/domain 落盘同口径（0700 目录 + 0600 文件原子写）：store 内容含模型中间状态，按敏感数据待。
	if err := filewrite.WriteAtomic(p, raw, 0o700); err != nil {
		slog.Warn("codemode store 落盘失败已忽略", "thread", threadID, "err", logging.ErrText(err, 200))
		return
	}
	// 新路径写成功即清旧扁平文件，完成一次懒迁移。
	if legacy := codemodeLegacyStorePath(dir, threadID); legacy != "" {
		_ = os.Remove(legacy)
	}
}
