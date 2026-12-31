package engine

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/tools"
)

// codemodeTimeout bounds one snippet: sobek has no timers/event loop to wake
// a stuck script, so the watchdog must be able to interrupt it from outside.
var codemodeTimeout = 60 * time.Second

const (
	codemodeMaxOutputBytes = tools.ToolOutputMaxBytes
	codemodeMaxOutputItems = tools.ToolOutputMaxLines
	// store 上限防单脚本把跨调用仓库写成无界内存/磁盘：单条目与全量同时设顶，
	// 超限以 RangeError 抛回 JS 让脚本自己降级，而不是静默截断坏数据。
	// 计量口径与 store.json 落盘形状一致（见 codemodeStoreEntryBytes）：key 与 value 都计入，
	// 单条目上限含 key+value，全量上限为全部条目之和。
	codemodeStoreMaxValueBytes = 256 << 10
	codemodeStoreMaxTotalBytes = 1 << 20
)

// codemodeCallable 是片段内可调的内置工具：写类工具与外层走同一条
// execWithRepoLock 通道，只是审计与锁粒度下沉到每次嵌套调用（见 codDispatch）。
var codemodeCallable = []string{"read", "ls", "grep", "find", "write", "edit", "exec", "ast_grep", "ast_grep_test", "ast_grep_debug", "ast_outline"}

// codemodeBanned tools exist only as rejecting stubs, so calling one fails
// with a clear error instead of "not a function" or, worse, a silent no-op.
// codemode 自身仍禁：嵌套片段会绕过片段边界/看门狗/输出收敛/store 事务；
// spawn 解禁是因为 codDispatch 走与 runTools 同源的 runSpawnTool 特判（镜像后台 exec 的受理点），
// 三层锁死/并发上限由 SpawnSubThread 权威保证，不再靠禁通道。
// ask_user 同禁：它挂起 turn 等用户决策，脚本片段不能阻塞等答（看门狗会误杀），
// 决策提问走顶层工具调用。
var codemodeBanned = []string{"codemode", "ask_user"}

// codemodeExit is the vm.Interrupt payload for exit(): an uncatchable stop
// keeps JS try/catch from accidentally swallowing an explicit exit.
type codemodeExit struct{ value any }

// codemodeTimedOut is the vm.Interrupt payload from the watchdog goroutine.
type codemodeTimedOut struct{}

// codemodeCollector bounds what reaches the model's context: nested tool
// output never lands here unless the script puts it there (or stays silent).
// 超限后不再往内存里攒全文，而是流式落 spill 文件（见 spillNow），
// 结果只回截断前缀 + full output 路径，与 exec 的截断口径一致。
type codemodeCollector struct {
	parts     []string
	bytes     int
	lines     int
	truncated bool
	// toolResults backs the silent-script fallback (bare await aggregate),
	// capped separately so discarded reads cannot grow memory without bound.
	toolResults []string
	toolBytes   int
	toolLines   int
	toolCapped  bool
	// spillDir/spillName/spill/spillPath/spillOff/spillDone 组成截断落盘状态：
	// spillDir 为 Thread 的 tool-outputs 目录（ctx 注入），为空时落系统临时目录；
	// spillOff 表示建文件失败后停试（结果仍回截断文本，不因落盘失败炸片段）。
	spillDir    string
	spillName   string
	spill       codemodeSpillWriter
	spillPath   string
	spillBytes  int64
	spillOff    bool
	spillCapped bool
	spillDone   bool
}

type codemodeSpillWriter interface {
	WriteString(string) (int, error)
	Sync() error
	Close() error
}

// openCodemodeSpillFn 由测试覆写以注入落盘故障；默认走 tools.OpenSpillFile。
var openCodemodeSpillFn = func(dir, callID string) (codemodeSpillWriter, string, error) {
	f, path, err := tools.OpenSpillFile(dir, callID)
	if err != nil {
		return nil, "", err
	}
	return f, path, nil
}

func newCodemodeCollector(dir, callID string) *codemodeCollector {
	return &codemodeCollector{spillDir: dir, spillName: callID + "-codemode"}
}

func (c *codemodeCollector) add(part string) {
	partLines := tools.CountOutputLines(part)
	if !c.truncated && len(c.parts)+1 <= codemodeMaxOutputItems && c.lines+partLines <= codemodeMaxOutputItems && c.bytes+len(part)+1 <= codemodeMaxOutputBytes {
		c.parts = append(c.parts, part)
		c.bytes += len(part) + 1
		c.lines += partLines
		return
	}
	c.truncated = true
	c.spillWrite(part)
}

// openSpill 懒建 spill 文件：溢出续写时把已保留前缀一并补进文件，
// 之后所有溢出文本只进文件不再进内存，避免“为截断而全量驻留”把上限形同虚设。
func (c *codemodeCollector) openSpill() { c.openSpillMode(true) }

// openSpillMode 的 writePrefix=false 供 spillText 整段落盘用：全文已含前缀，
// 再写前缀只会让落盘文件重复头段。
func (c *codemodeCollector) openSpillMode(writePrefix bool) {
	if c.spill != nil || c.spillOff || c.spillDone {
		return
	}
	f, path, err := openCodemodeSpillFn(c.spillDir, c.spillName)
	if err != nil {
		slog.Warn("codemode 截断落盘失败", "dir", c.spillDir, "err", logging.ErrText(err, 200))
		c.spillOff = true
		return
	}
	c.spill = f
	c.spillPath = path
	if writePrefix {
		for _, p := range c.parts {
			c.writeSpill(p)
		}
	}
}

func (c *codemodeCollector) spillWrite(part string) {
	if c.spillOff || c.spillDone {
		return
	}
	c.openSpill()
	c.writeSpill(part)
}

func (c *codemodeCollector) writeSpill(part string) {
	if c.spill == nil || c.spillOff {
		return
	}
	data := part + "\n"
	remain := int64(tools.ToolOutputMaxSpillBytes) - c.spillBytes
	if remain <= 0 {
		c.spillCapped = true
		return
	}
	if int64(len(data)) > remain {
		data = data[:remain]
		c.spillCapped = true
	}
	n, err := c.spill.WriteString(data)
	c.spillBytes += int64(n)
	if err == nil && n == len(data) {
		return
	}
	slog.Warn("codemode 截断落盘写入失败", "path", c.spillPath, "err", logging.ErrText(err, 200))
	c.spillOff = true
	path := c.spillPath
	if c.spill != nil {
		_ = c.spill.Close()
		c.spill = nil
	}
	c.spillPath = ""
	c.spillBytes = 0
	if path != "" {
		_ = os.Remove(path)
	}
}

// spillText 把整段已组装文本（返回值/静默回退溢出）一次落盘，供尚未走过 add 溢出路径的截断收尾用。
func (c *codemodeCollector) spillText(full string) {
	if c.spillOff || c.spillDone || c.spillPath != "" {
		return
	}
	c.openSpillMode(false)
	if c.spill == nil {
		return
	}
	c.writeSpill(full)
}

// closeSpill 关 spill 文件并返回路径与是否成功（幂等）：收尾时调用，之后溢出写入直接丢弃。
func (c *codemodeCollector) closeSpill() (string, bool) {
	if c.spill != nil {
		serr := c.spill.Sync()
		cerr := c.spill.Close()
		c.spill = nil
		if serr != nil || cerr != nil {
			// Sync/Close 报错说明文件可能不完整，清路径并回失败标记，
			// 不让下游拿这个路径当完整输出。
			slog.Warn("codemode 截断落盘收尾失败", "path", c.spillPath, "syncErr", serr, "closeErr", cerr)
			path := c.spillPath
			c.spillOff = true
			c.spillCapped = false
			c.spillPath = ""
			_ = os.Remove(path)
			return "", false
		}
	}
	if c.spillPath != "" {
		c.spillDone = true
	}
	return c.spillPath, true
}

// spilled 表示本次 codemode 结果已带落盘路径（结构化标记，供引擎跳过二次截断）。
func (c *codemodeCollector) spilled() bool {
	return c.spillPath != "" && !c.spillOff
}

// spillNote 返回截断落盘的尾注，收尾统一拼在截断文本之后（与工具统一落盘口径同语义）：
// 路径单独一行，下一步读取指引另起一行，模型可直接用 read 的 offset/limit 续读。
func (c *codemodeCollector) spillNote() string {
	p, ok := c.closeSpill()
	if !ok {
		return "...[full output could not be saved]"
	}
	if p == "" || !c.truncated {
		return ""
	}
	note := "full output: " + p + "\nUse read with offset/limit to continue."
	if c.spillCapped {
		note = fmt.Sprintf("...[spill file capped at %d bytes; later output omitted]\n", tools.ToolOutputMaxSpillBytes) + note
	}
	return note
}

func (c *codemodeCollector) addToolResult(out string) {
	if c.toolCapped {
		return
	}
	if c.toolBytes+len(out)+1 > codemodeMaxOutputBytes || c.toolLines+tools.CountOutputLines(out) > codemodeMaxOutputItems {
		c.toolCapped = true
		return
	}
	c.toolResults = append(c.toolResults, out)
	c.toolBytes += len(out) + 1
	c.toolLines += tools.CountOutputLines(out)
}

func (c *codemodeCollector) String() string {
	out := strings.Join(c.parts, "\n")
	if c.truncated {
		note := fmt.Sprintf("...[codemode output truncated: over %d bytes or %d items]", codemodeMaxOutputBytes, codemodeMaxOutputItems)
		if budget := codemodeMaxOutputBytes - len(note) - 1; budget >= 0 && len(out) > budget {
			out = out[:budget]
			if i := strings.LastIndexByte(out, '\n'); i > 0 {
				out = out[:i]
			}
		}
		if out != "" {
			out += "\n"
		}
		out += note
	}
	return out
}

// appendCodemodeNote 追加 spill 尾注并保证最终文本不超过字节上限（尾注优先保留）。
func appendCodemodeNote(out, note string) string {
	if note == "" {
		return out
	}
	if budget := codemodeMaxOutputBytes - len(note) - 1; budget >= 0 && len(out) > budget {
		out = out[:budget]
		if i := strings.LastIndexByte(out, '\n'); i > 0 {
			out = out[:i]
		}
	}
	if out != "" {
		out += "\n"
	}
	return out + note
}

// output 是收尾口径：截断文本后拼 spill 尾注并关文件，错误路径与成功路径共用同一拼法。
func (c *codemodeCollector) output() string {
	return appendCodemodeNote(c.String(), c.spillNote())
}

// assemble merges emitted output, an optional return/exit value, and the
// silent-script fallback, then applies the hard byte cap last.
func (c *codemodeCollector) assemble(extra string, hasExtra bool) string {
	out := c.String()
	if hasExtra && extra != "" {
		if out != "" {
			out += "\n"
		}
		out += extra
	}
	if out == "" && !hasExtra && !c.truncated && len(c.parts) == 0 && len(c.toolResults) > 0 {
		out = strings.Join(c.toolResults, "\n")
	}
	if tools.CountOutputLines(out) > codemodeMaxOutputItems {
		if !c.truncated {
			c.truncated = true
			c.spillText(out)
		}
		lines := strings.Split(out, "\n")
		if len(lines) > codemodeMaxOutputItems {
			out = strings.Join(lines[:codemodeMaxOutputItems], "\n")
		}
		out += fmt.Sprintf("\n...[codemode output truncated: over %d lines]", codemodeMaxOutputItems)
	}
	if len(out) > codemodeMaxOutputBytes {
		// 返回值/静默回退也可能单独溢出：尚未走 add 溢出路径时整段落盘，
		// 已走过时 spill 文件已含 emit 全文，这里只截断显示文本。
		if !c.truncated {
			c.truncated = true
			c.spillText(out)
		}
		marker := fmt.Sprintf("\n...[codemode output truncated: over %d bytes]", codemodeMaxOutputBytes)
		if budget := codemodeMaxOutputBytes - len(marker); budget >= 0 && len(out) > budget {
			out = out[:budget]
			if i := strings.LastIndexByte(out, '\n'); i > 0 {
				out = out[:i]
			}
		}
		out += marker
	}
	return appendCodemodeNote(out, c.spillNote())
}
