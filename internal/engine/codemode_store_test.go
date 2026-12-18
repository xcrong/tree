package engine

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// 复现：store(key, value) 的字节上限只算 value 不算 key，
// 长 key 循环把内存与 store.json 写到远超 1MB 设计口径。
// 锁死口径：上限按 key+value 的实际落盘字节计（与 store.json 同形状），
// 触发 RangeError 后成功提交的 store 总量与磁盘文件都不超上限；单条目上限同样计入 key。
func TestCodemodeStoreCountsKeyBytes(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)

	// 长 key 循环：每条约 1KB，写在账上（key+value）远超 1MB，必须在越限处拒。
	code := `let n = 0, msg = "none";
	try { for (let i = 0; i < 2000; i++) { store("k".repeat(1000) + i, 1); n++; } }
	catch (err) { msg = String(err); }
	text("n=" + n + " msg=" + msg);`
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, code))
	if res.IsErr {
		t.Fatalf("脚本自身捕获越限，片段不应失败: %q", res.Output)
	}
	if !strings.Contains(res.Output, "store total over") {
		t.Fatalf("长 key 循环应触发总量 RangeError，实际输出 %q", trimTestOutput(res.Output))
	}

	// 内存层：逐条按 key+value 落盘字节累计不得超上限，且确实在越限处止步。
	e.codestoreMu.Lock()
	mem := e.codestores[th.ID]
	total := 0
	for k, v := range mem {
		raw, err := json.Marshal(v)
		if err != nil {
			e.codestoreMu.Unlock()
			t.Fatalf("store 值不可编码: %v", err)
		}
		total += codemodeStoreEntryBytes(k, raw)
	}
	e.codestoreMu.Unlock()
	if total > codemodeStoreMaxTotalBytes {
		t.Fatalf("内存 store 总量 %d 超上限 %d", total, codemodeStoreMaxTotalBytes)
	}
	if len(mem) == 0 || len(mem) >= 2000 {
		t.Fatalf("应在越限处止步（0 < 条数 < 2000），实际 %d 条", len(mem))
	}

	// 磁盘：store.json 实际字节数不得超上限。
	info, err := os.Stat(codemodeStorePath(storeDir, th.ID))
	if err != nil {
		t.Fatalf("store 应落盘: %v", err)
	}
	if info.Size() > codemodeStoreMaxTotalBytes {
		t.Fatalf("store.json %d 字节超上限 %d", info.Size(), codemodeStoreMaxTotalBytes)
	}

	// 单条目上限同样计入 key：key 自身到顶再加一个微小 value 即拒。
	longKey := `store("k".repeat(` + strconv.Itoa(codemodeStoreMaxValueBytes) + `), 1); text("stored");`
	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, longKey))
	if !res.IsErr {
		t.Fatalf("超长 key 单条目应被拒，实际成功: %q", trimTestOutput(res.Output))
	}
	if !strings.Contains(res.Output, "entry over") {
		t.Fatalf("应以单条目超限拒绝，实际输出 %q", trimTestOutput(res.Output))
	}
}

// trimTestOutput 只用于失败信息截断，避免把长 key 全文打进测试日志。
func trimTestOutput(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
