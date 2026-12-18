// Package domain 追加的持久化：~/.local/share/tree/threads/<th_ID>/。
// 一个 Thread 一个目录：meta.json 存 Thread 头（除 Messages 外全量），
// thread.jsonl 存消息流（每行一个 Message，只追加不重写）。
// 目录 0700、文件 0600；meta.json 原子写（tmp+rename），
// thread.jsonl 追加写（打开后先校正尾部记录边界，Sync+0600，写失败回滚到写前 offset）。
// 唯一的重写入口是 TruncateThreadMessages（持久层自对齐的显式压实，见 engine.persistTailLocked），
// 正常写入路径只有 Save*Meta（重写小 meta）与 Append（追加消息）。
package domain

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/filewrite"
)

// ThreadsDir 返回 ~/.local/share/tree/threads。
// 家目录取不到时回退 TempDir，保证永不空返。
func ThreadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".local", "share", "tree", "threads")
}

// ensureThreadsDir 建目录（0700，多级）。
func ensureThreadsDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("建 Thread 目录失败: %w", err)
	}
	return nil
}

// threadHeader 是 meta.json 的形状：除 Messages 外全量
// （Children/Kind/Verdict/Diff/Usage/Draft 都在内，Diff 按 JSON base64 存）。
// Thread 与 SubThread 共用同一落盘形状：Thread 的 ParentThreadID 为空，
// SubThread 的 Children 为空。旧盘无 Usage/Draft/LastInputTokens 键时回零值。
type threadHeader struct {
	ID              string
	BranchID        string
	ParentThreadID  string
	Children        []string
	Kind            ThreadKind
	Title           string
	Status          Status
	Summary         string
	Diff            []byte
	Verdict         string
	Workspaces      []Workspace
	ProviderID      string
	Model           string
	ThinkingEffort  string
	Usage           Usage
	LastInputTokens int
	Draft           string
	WakeQueue       []Block
	BgJobs          []BackgroundJob
}

func headerOfThread(t Thread) threadHeader {
	return threadHeader{
		ID: t.ID, BranchID: t.BranchID, ParentThreadID: "",
		Children: t.Children,
		Kind:     t.Kind, Title: t.Title, Status: t.Status,
		Summary: t.Summary, Diff: t.Diff, Verdict: t.Verdict,
		Workspaces: t.Workspaces, ProviderID: t.ProviderID, Model: t.Model,
		ThinkingEffort: t.ThinkingEffort, Usage: t.Usage, LastInputTokens: t.LastInputTokens, Draft: t.Draft, WakeQueue: t.WakeQueue, BgJobs: t.BgJobs,
	}
}

func headerOfSubThread(s SubThread) threadHeader {
	return threadHeader{
		ID: s.ID, BranchID: s.BranchID, ParentThreadID: s.ParentThreadID,
		Kind: s.Kind, Title: s.Title, Status: s.Status,
		Summary: s.Summary, Diff: s.Diff, Verdict: s.Verdict,
		Workspaces: s.Workspaces, ProviderID: s.ProviderID, Model: s.Model,
		ThinkingEffort: s.ThinkingEffort, Usage: s.Usage, LastInputTokens: s.LastInputTokens, Draft: s.Draft,
	}
}

func (h threadHeader) thread(msgs []Message) Thread {
	return Thread{
		ID: h.ID, BranchID: h.BranchID,
		Kind: h.Kind, Title: h.Title, Status: h.Status,
		Messages: msgs,
		Summary:  h.Summary, Diff: h.Diff, Verdict: h.Verdict,
		Workspaces: h.Workspaces, Children: h.Children,
		ProviderID: h.ProviderID, Model: h.Model, ThinkingEffort: h.ThinkingEffort, Usage: h.Usage,
		LastInputTokens: h.LastInputTokens,
		Draft:           h.Draft,
		WakeQueue:       h.WakeQueue,
		BgJobs:          h.BgJobs,
	}
}

func (h threadHeader) subThread(msgs []Message) SubThread {
	return SubThread{
		ID: h.ID, BranchID: h.BranchID, ParentThreadID: h.ParentThreadID,
		Kind: h.Kind, Title: h.Title, Status: h.Status,
		Messages: msgs,
		Summary:  h.Summary, Diff: h.Diff, Verdict: h.Verdict,
		Workspaces: h.Workspaces,
		ProviderID: h.ProviderID, Model: h.Model, ThinkingEffort: h.ThinkingEffort, Usage: h.Usage,
		LastInputTokens: h.LastInputTokens,
		Draft:           h.Draft,
	}
}

// validPrefixedID 校验带前缀 ID 前段：拒空/超长/路径逃逸，且必须为 prefix 前缀（label 进错误文案）。
// 至少拒 "."/".."/".."子串/NUL 与 "/" "\"。超长上限 128：防止超长文件名拖慢目录扫描。
func validPrefixedID(label, prefix, id string) error {
	if id == "" {
		return fmt.Errorf("%s ID 为空", label)
	}
	if len(id) > 128 {
		return fmt.Errorf("%s ID 过长 %q", label, id)
	}
	if !strings.HasPrefix(id, prefix) {
		return fmt.Errorf("%s ID 非法 %q，必须 %s 前缀", label, id, prefix)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("%s ID 非法 %q", label, id)
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("%s ID 非法 %q", label, id)
	}
	return nil
}

// validThreadID 校验 Thread ID：拒空/超长/路径逃逸，且必须为 th_ 前缀。
func validThreadID(id string) error {
	return validPrefixedID("Thread", "th_", id)
}

// threadDir 返回该 Thread 的目录：storeDir/<th_ID>。
func threadDir(dir, id string) string {
	return filepath.Join(dir, id)
}

// atomicWriteFile tmp+rename 原子写单个小文件（0600）：meta.json/thread.jsonl/附件/Branch 文件共用。
// 实现收敛在 internal/filewrite，本处仅保目录 0700 口径与线程 id 上下文。
func atomicWriteFile(td, name string, data []byte, id string) error {
	if err := ensureThreadsDir(td); err != nil {
		return err
	}
	if err := filewrite.WriteAtomic(filepath.Join(td, name), data, 0o700); err != nil {
		slog.Warn("原子写失败", "thread", id, "file", name, "err", err.Error())
		return fmt.Errorf("文件 %s 落盘失败: %w", id, err)
	}
	return nil
}

// SaveThreadMeta 重写该 Thread 的 meta.json（不碰 thread.jsonl 已有内容）。
// 空消息流也保证一个空 thread.jsonl 存在，目录形状恒为 meta.json + thread.jsonl。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveThreadMeta(dir string, t Thread) error {
	return saveMeta(dir, headerOfThread(t))
}

// SaveSubThreadMeta 重写该 SubThread 的 meta.json，与 SaveThreadMeta 共用 th_ 序列与目录形状。
func SaveSubThreadMeta(dir string, s SubThread) error {
	return saveMeta(dir, headerOfSubThread(s))
}

// saveMeta 重写 meta.json（Thread/SubThread 共用）：空消息流也保证 thread.jsonl 存在。
func saveMeta(dir string, h threadHeader) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(h.ID); err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("Thread %s 元数据编码失败: %w", h.ID, err)
	}
	raw = append(raw, '\n')
	td := threadDir(dir, h.ID)
	if err := atomicWriteFile(td, "meta.json", raw, h.ID); err != nil {
		return err
	}
	return ensureThreadFile(td, h.ID)
}

// ensureThreadFile Thread 目录下缺 thread.jsonl 即建空（0600），已有不碰。
func ensureThreadFile(td, id string) error {
	mp := filepath.Join(td, "thread.jsonl")
	if _, err := os.Stat(mp); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("Thread %s 消息流状态检查失败: %w", id, err)
	}
	f, err := os.OpenFile(mp, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("Thread %s 消息流建空失败: %w", id, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("Thread %s 消息流建空关闭失败: %w", id, err)
	}
	return nil
}

// AppendThreadMessages 把一批 Message 追加到 thread.jsonl 尾部（O_APPEND，只追加不重写）。
// 追加前先校正尾部记录边界（prepareAppendTail）：flush 中断/断电/ENOSPC 留下的半截尾行
// 不先处理，新消息会拼在残片后面合成非法 JSON 行，读时整行丢弃。
// 写入中途失败把文件截回写前 offset（rollbackAppend）：调用方不推进已落盘计数，
// 下次重发同一批，不截回去就会整批重复。
// 空批次直接 nil；目录不存在即建（0700），文件不存在即建（0600）。
// 失败返回 error，调用方只 warn 不崩业务（计数不推进，下次 save 重试补齐）。
func AppendThreadMessages(dir, id string, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	td := threadDir(dir, id)
	if err := ensureThreadsDir(td); err != nil {
		return err
	}
	// O_RDWR：尾部校正要读回尾段。读/写共用同一次打开与同一次 Stat，不多开文件。
	f, err := os.OpenFile(filepath.Join(td, "thread.jsonl"), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("Thread %s 消息文件打开失败: %w", id, err)
	}
	// start 是校正后的记录边界：既是追加起点，也是写失败时回滚的落点。
	start, terr := prepareAppendTail(f, id)
	if terr != nil {
		_ = f.Close()
		return terr
	}
	bw := bufio.NewWriter(f)
	var werr error
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			werr = fmt.Errorf("Thread %s 消息 %d 编码失败: %w", id, i, merr)
			break
		}
		if _, werr = bw.Write(mraw); werr != nil {
			break
		}
		if werr = bw.WriteByte('\n'); werr != nil {
			break
		}
	}
	if werr == nil {
		werr = bw.Flush()
	}
	if werr == nil {
		werr = f.Sync()
	}
	if werr != nil {
		// 回滚本身失败要进错误串，不能静默：文件处于半截状态，下次重发会拼在残片后面。
		if rerr := rollbackAppend(f, start); rerr != nil {
			werr = fmt.Errorf("Thread %s 追加失败: %w；回滚失败: %v", id, werr, rerr)
		}
	}
	if cerr := f.Close(); cerr != nil && werr == nil {
		werr = fmt.Errorf("Thread %s 消息文件关闭失败: %w", id, cerr)
	}
	return werr
}

// prepareAppendTail 校正 thread.jsonl 尾部到完整记录边界，返回追加起点。
// 判据与读侧 readThreadMessages 同口径（一行一条 Message，以 '\n' 结尾）：
//   - 空文件或末尾已是 '\n'：正常路径，一次 Stat + 读 1 字节，不碰文件，返回 size；
//   - 末尾不是 '\n'：取末段（上一个 '\n' 之后到 EOF）试 json.Unmarshal 成 Message——
//     能解析说明记录写全了只是缺结尾换行，补一个 '\n' 保住它（读侧已把它计为有效条数，
//     擅自定义为「残片」截掉会让下次追加重复落一条）；解析不了才是残片，截到上一个 '\n' 之后。
//
// 只动尾部这一截，不重写整个文件（热路径上不加 IO）。
func prepareAppendTail(f *os.File, id string) (int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("Thread %s 消息文件状态检查失败: %w", id, err)
	}
	size := fi.Size()
	if size == 0 {
		return 0, nil
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, size-1); err != nil {
		return 0, fmt.Errorf("Thread %s 消息文件尾部读取失败: %w", id, err)
	}
	if last[0] == '\n' {
		return size, nil
	}
	nl, err := lastNewlineOffset(f, size-1)
	if err != nil {
		return 0, fmt.Errorf("Thread %s 消息文件尾部定位失败: %w", id, err)
	}
	segStart := nl + 1 // 一个换行都没有时为 0（整个文件就是一条残行）
	seg := make([]byte, size-segStart)
	if _, err := f.ReadAt(seg, segStart); err != nil {
		return 0, fmt.Errorf("Thread %s 消息文件残尾读取失败: %w", id, err)
	}
	var m Message
	if json.Unmarshal([]byte(strings.TrimSpace(string(seg))), &m) == nil {
		// O_APPEND 下 Write 落在 EOF，正好给这条完整记录补上结尾换行。
		if _, err := f.Write([]byte{'\n'}); err != nil {
			return 0, fmt.Errorf("Thread %s 消息文件补尾换行失败: %w", id, err)
		}
		return size + 1, nil
	}
	if err := f.Truncate(segStart); err != nil {
		return 0, fmt.Errorf("Thread %s 消息残尾截断失败: %w", id, err)
	}
	slog.Warn("Thread 消息流尾部残片已截除", "thread", id, "from", segStart, "to", size)
	return segStart, nil
}

// lastNewlineOffset 反向分块找 [0,end) 内最后一个 '\n' 的偏移；没有返回 -1。
func lastNewlineOffset(f *os.File, end int64) (int64, error) {
	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	for end > 0 {
		n := int64(chunk)
		if end < n {
			n = end
		}
		start := end - n
		if _, err := f.ReadAt(buf[:n], start); err != nil {
			return -1, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i), nil
		}
		end = start
	}
	return -1, nil
}

// rollbackAppend 把文件截回写前 offset 并落盘：写入中途失败时调用方不推进已落盘计数，
// 下次 save 会重发整批，半截写进去的行必须先抹掉。
func rollbackAppend(f *os.File, start int64) error {
	if err := f.Truncate(start); err != nil {
		return fmt.Errorf("截回 offset %d 失败: %w", start, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("截回 offset %d 后落盘失败: %w", start, err)
	}
	return nil
}

// RewriteThreadMessages 全量重写 thread.jsonl（压缩的唯一重写入口）：
// 把 msgs 原样落盘，调用方须持有 engine 锁做并发串行。
// dir 空/ID 非法直接报错；msgs 为空即清空为 0 条。
func RewriteThreadMessages(dir, id string, msgs []Message) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	var sb strings.Builder
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return fmt.Errorf("Thread %s 消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	return atomicWriteFile(threadDir(dir, id), "thread.jsonl", []byte(sb.String()), id)
}

// ThreadArtifactDir 返回 Thread 目录下的子产物目录（tool-outputs/codemode/snapshots）。
// 子产物与 meta.json/thread.jsonl 同属一个 Thread 目录，删除 Thread 时随 RemoveAll 级联清理；
// dir 空/ID 非法/子目录名非法直接报错。
func ThreadArtifactDir(dir, id, sub string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return "", err
	}
	if sub == "" || sub == "." || strings.ContainsAny(sub, "/\\\x00") || strings.Contains(sub, "..") {
		return "", fmt.Errorf("Thread %s 子目录名非法: %q", id, sub)
	}
	return filepath.Join(threadDir(dir, id), sub), nil
}

// ThreadToolOutputDir 是工具截断全文的落盘目录：storeDir/<th_ID>/tool-outputs。
func ThreadToolOutputDir(dir, id string) (string, error) {
	return ThreadArtifactDir(dir, id, "tool-outputs")
}

// ThreadCodemodeDir 是 codemode 跨调用 store 的落盘目录：storeDir/<th_ID>/codemode。
func ThreadCodemodeDir(dir, id string) (string, error) {
	return ThreadArtifactDir(dir, id, "codemode")
}

// ThreadSnapshotDir 是手动压缩快照目录：storeDir/<th_ID>/snapshots。
func ThreadSnapshotDir(dir, id string) (string, error) {
	return ThreadArtifactDir(dir, id, "snapshots")
}

// SaveSnapshot 把当前消息流原样另存为 <th_ID>/snapshots/<timestamp>.jsonl，返回落盘路径。
// 与 thread.jsonl 完全分离：只新增归档文件，不碰Thread主消息流，调用方自行决定是否截断。
// dir 空/ID 非法直接报错；时间戳带纳秒，避免同一Thread连续快照撞名。
func SaveSnapshot(dir, id string, msgs []Message) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return "", err
	}
	var sb strings.Builder
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return "", fmt.Errorf("Thread %s 快照消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + ".jsonl"
	sd, err := ThreadSnapshotDir(dir, id)
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(sd, name, []byte(sb.String()), id); err != nil {
		return "", err
	}
	return filepath.Join(sd, name), nil
}

// TruncateThreadMessages 把 thread.jsonl 重写为前 keep 条（内存消息流短于已落盘计数时的显式压实）。
// 这是消息流唯一的重写入口；正常写入路径只追加。keep 越界报错。
// 文件缺失视为 0 条（keep==0 即 nil，keep>0 报错）。
func TruncateThreadMessages(dir, id string, keep int) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	if keep < 0 {
		return fmt.Errorf("Thread %s 截断 keep %d 非法", id, keep)
	}
	td := threadDir(dir, id)
	msgs, err := readThreadMessages(td, id)
	if err != nil {
		return err
	}
	if keep > len(msgs) {
		return fmt.Errorf("Thread %s 截断 keep %d 越界（现行 %d）", id, keep, len(msgs))
	}
	if keep == len(msgs) {
		return nil
	}
	var sb strings.Builder
	for i := 0; i < keep; i++ {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return fmt.Errorf("Thread %s 消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	return atomicWriteFile(td, "thread.jsonl", []byte(sb.String()), id)
}

// readThreadMessages 读 Thread 目录下 thread.jsonl：每行一个 Message。
// 文件缺失视为 0 条（nil,nil）；坏行只 warn 跳过该行；读失败返回 error。
func readThreadMessages(td, id string) ([]Message, error) {
	f, err := os.Open(filepath.Join(td, "thread.jsonl"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Thread %s 消息流读失败: %w", id, err)
	}
	defer f.Close()
	var msgs []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m Message
		if uerr := json.Unmarshal([]byte(line), &m); uerr != nil {
			slog.Warn("Thread 消息行损坏已跳过", "thread", id, "msgs", len(msgs), "err", uerr.Error())
			continue
		}
		msgs = append(msgs, m)
	}
	if serr := sc.Err(); serr != nil {
		return nil, fmt.Errorf("Thread %s 消息流读失败: %w", id, serr)
	}
	return msgs, nil
}

// loadOne 读单个 Thread 目录：meta.json + thread.jsonl。
// 无 meta 即无此 Thread（旧扁平文件不读不迁）；meta 坏/ID 与目录名不符则整目录跳过。
func loadOne(dir, id string) (threadHeader, []Message, bool) {
	if err := validThreadID(id); err != nil {
		slog.Warn("Thread ID 非法，整目录跳过", "thread", id)
		return threadHeader{}, nil, false
	}
	td := threadDir(dir, id)
	mraw, err := os.ReadFile(filepath.Join(td, "meta.json"))
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("Thread 元数据读失败，整目录跳过", "thread", id, "err", err.Error())
		}
		return threadHeader{}, nil, false
	}
	var h threadHeader
	if uerr := json.Unmarshal(mraw, &h); uerr != nil || h.ID == "" {
		msg := ""
		if uerr != nil {
			msg = uerr.Error()
		}
		slog.Warn("Thread 元数据损坏，整目录跳过", "thread", id, "err", msg)
		return threadHeader{}, nil, false
	}
	if h.ID != id {
		slog.Warn("Thread 目录名与元数据 ID 不符，整目录跳过", "dir", id, "id", h.ID)
		return threadHeader{}, nil, false
	}
	msgs, err := readThreadMessages(td, id)
	if err != nil {
		slog.Warn("Thread 消息流读失败，整目录跳过", "thread", id, "err", err.Error())
		return threadHeader{}, nil, false
	}
	return h, msgs, true
}

// LoadAll 读 dir 下全部 th_*/ Thread 目录，按 th_N 数字序排。
// 非目录条目一律忽略（旧扁平 th_*.jsonl 不读不迁）；非 th_ 前缀目录跳过。
// 目录不存在=首次启动，返回空不报错。
// 收录后做 Children 清洗：去重+剔除自环+剪掉 dangling（指向不存在 SubThread 的边），
// 防环/脏边导致 cancelDFS 栈溢出或侧栏挂空。
func LoadAll(dir string) ([]Thread, []SubThread, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("读 Thread 目录失败: %w", err)
	}
	var threads []Thread
	var subs []SubThread
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "th_") {
			continue
		}
		h, msgs, ok := loadOne(dir, e.Name())
		if !ok {
			continue
		}
		if h.ParentThreadID == "" {
			threads = append(threads, h.thread(msgs))
		} else {
			subs = append(subs, h.subThread(msgs))
		}
	}
	// Children 清洗：建 SubThread 存在集，先去重+剔自环，再剪 dangling。
	present := make(map[string]bool, len(subs))
	for _, s := range subs {
		present[s.ID] = true
	}
	for i := range threads {
		seen := make(map[string]bool, len(threads[i].Children))
		kept := make([]string, 0, len(threads[i].Children))
		for _, cid := range threads[i].Children {
			if cid == threads[i].ID {
				continue
			}
			if seen[cid] {
				continue
			}
			seen[cid] = true
			if !present[cid] {
				slog.Warn("Thread Children 指向缺失 SubThread 已剪枝", "thread", threads[i].ID, "child", cid)
				continue
			}
			kept = append(kept, cid)
		}
		threads[i].Children = kept
	}
	sort.Slice(threads, func(i, j int) bool { return CompareThreadID(threads[i].ID, threads[j].ID) < 0 })
	sort.Slice(subs, func(i, j int) bool { return CompareThreadID(subs[i].ID, subs[j].ID) < 0 })
	return threads, subs, nil
}

// DeleteThreadDir 删 threads/<id>/ 整目录：删除 Thread 的落盘（meta.json + thread.jsonl）。
// 不存在视为已删，返回 nil（幂等，重试不报错）；
// ID 非法拒绝（与 SaveThreadMeta 同口径 validThreadID，防路径逃逸）。
func DeleteThreadDir(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	if err := os.RemoveAll(threadDir(dir, id)); err != nil {
		return fmt.Errorf("Thread %s 删盘失败: %w", id, err)
	}
	// 旧布局残留（storeDir/snapshots/<id>/、storeDir/codemode_<id>.json）同步清理；
	// 旧全局 codemode spill 无 thread 归属映射，保留不动避免误删其他 Thread 引用。
	_ = os.RemoveAll(filepath.Join(dir, "snapshots", id))
	_ = os.Remove(filepath.Join(dir, "codemode_"+id+".json"))
	return nil
}

// ---------- Branch 落盘：storeDir 下 br_*.json（单对象 JSON，非 jsonl） ----------

// branchFile 是 Branch 的落盘形状：绑定单文件夹 + Thread ID，不跑 LLM。
type branchFile struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	ThreadIDs  []string    `json:"threadIds"`
	Workspaces []Workspace `json:"workspaces,omitempty"`
}

// validBranchID 校验 Branch ID：拒空/超长/路径逃逸，且必须为 br_ 前缀
// （与 th_ Thread 目录互斥，LoadAll 只收 th_ 前缀目录，互不干扰）。
func validBranchID(id string) error {
	return validPrefixedID("Branch", "br_", id)
}

// SaveBranch 全量重写该 Branch 的 br_<n>.json（tmp+rename 原子写，0600）。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveBranch(dir string, b Branch) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validBranchID(b.ID); err != nil {
		return err
	}
	if err := ensureThreadsDir(dir); err != nil {
		return err
	}
	ids := append([]string(nil), b.ThreadIDs...)
	if ids == nil {
		ids = []string{}
	}
	ws := CloneWorkspaces(b.Workspaces)
	raw, err := json.Marshal(branchFile{ID: b.ID, Title: b.Title, ThreadIDs: ids, Workspaces: ws})
	if err != nil {
		return fmt.Errorf("Branch %s 编码失败: %w", b.ID, err)
	}
	raw = append(raw, '\n')
	if err := atomicWriteFile(dir, b.ID+".json", raw, b.ID); err != nil {
		return fmt.Errorf("Branch %s 落盘失败: %w", b.ID, err)
	}
	return nil
}

// LoadBranches 读 dir 下全部 br_*.json，按 br_N 数字序排。
// 非 br_ 前缀/坏文件/空文件一律跳过（warn）；目录不存在=首次启动，返回空。
// 收录后做 ThreadIDs 清洗：去重 + 剪掉 dangling（指向不存在 Thread 的边），
// 防侧栏挂空。
func LoadBranches(dir string, present map[string]bool) ([]Branch, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读 Branch 目录失败: %w", err)
	}
	var out []Branch
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !strings.HasPrefix(e.Name(), "br_") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			slog.Warn("Branch快照读失败已跳过", "file", e.Name(), "err", rerr.Error())
			continue
		}
		var bf branchFile
		if uerr := json.Unmarshal(raw, &bf); uerr != nil || bf.ID == "" {
			msg := ""
			if uerr != nil {
				msg = uerr.Error()
			}
			slog.Warn("Branch 文件损坏已跳过", "file", e.Name(), "err", msg)
			continue
		}
		if want := bf.ID + ".json"; e.Name() != want {
			slog.Warn("Branch 文件名与头 ID 不符已跳过", "file", e.Name(), "id", bf.ID)
			continue
		}
		if verr := validBranchID(bf.ID); verr != nil {
			slog.Warn("Branch ID 非法已跳过", "file", e.Name(), "id", bf.ID)
			continue
		}
		seen := make(map[string]bool, len(bf.ThreadIDs))
		kept := make([]string, 0, len(bf.ThreadIDs))
		for _, tid := range bf.ThreadIDs {
			if seen[tid] {
				continue
			}
			seen[tid] = true
			if present != nil && !present[tid] {
				slog.Warn("Branch ThreadIDs 指向缺失 Thread 已剪枝", "branch", bf.ID, "thread", tid)
				continue
			}
			kept = append(kept, tid)
		}
		wscopy := CloneWorkspaces(bf.Workspaces)
		out = append(out, Branch{ID: bf.ID, Title: bf.Title, ThreadIDs: kept, Workspaces: wscopy})
	}
	sort.Slice(out, func(i, j int) bool { return CompareBranchID(out[i].ID, out[j].ID) < 0 })
	return out, nil
}

// DeleteBranchFile 删 <id>.json：删除 Branch 的落盘文件。
// 文件不存在视为已删（幂等）；ID 非法拒绝（防路径逃逸）。
func DeleteBranchFile(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("存储目录为空")
	}
	if err := validBranchID(id); err != nil {
		return err
	}
	p := filepath.Join(dir, id+".json")
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("Branch %s 删盘失败: %w", id, err)
	}
	return nil
}

// parseNum 解析 prefix+N 的 N；非前缀/数字非法返回 false。
func parseNum(prefix, id string) (int, bool) {
	s, ok := strings.CutPrefix(id, prefix)
	if !ok || s == "" {
		return -1, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return -1, false
	}
	return n, true
}

// ComparePrefixedID 比较带前缀 ID：合法（可解析序号）优先于非法；双合法按序号，双非法按字典序。
func ComparePrefixedID(prefix, a, b string) int {
	na, oka := parseNum(prefix, a)
	nb, okb := parseNum(prefix, b)
	switch {
	case oka && okb:
		if na != nb {
			if na < nb {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	case oka:
		return -1
	case okb:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

// CompareThreadID 比较 th_N ID（合法优先，见 ComparePrefixedID）。
func CompareThreadID(a, b string) int { return ComparePrefixedID("th_", a, b) }

// CompareBranchID 比较 br_N ID（合法优先，见 ComparePrefixedID）。
func CompareBranchID(a, b string) int { return ComparePrefixedID("br_", a, b) }

// BranchNum 解析 br_N 的 N；非 br_ 前缀/数字非法返回 false。
func BranchNum(id string) (int, bool) {
	return parseNum("br_", id)
}

// MaxBranchNum 取最大 N；无有效 br_ 时返回 -1。
func MaxBranchNum(branches []Branch) int {
	max := -1
	for _, b := range branches {
		if n, ok := BranchNum(b.ID); ok && n > max {
			max = n
		}
	}
	return max
}

// ThreadNum 解析 th_N 的 N；非 th_ 前缀/数字非法返回 false。
// 恢复时用它求 max(th_N) 置 idSeq；解析失败的 ID 不计入（idSeq 从 0 起，不崩）。
// Thread 与 SubThread 共用单 th_ 序列。
func ThreadNum(id string) (int, bool) {
	return parseNum("th_", id)
}

// MaxThreadNum 取 Thread 与 SubThread 合并后的最大 N；
// 无有效 th_N 时返回 -1（调用方 idSeq 从 0 起）。
func MaxThreadNum(threads []Thread, subs []SubThread) int {
	max := -1
	for _, t := range threads {
		if n, ok := ThreadNum(t.ID); ok && n > max {
			max = n
		}
	}
	for _, s := range subs {
		if n, ok := ThreadNum(s.ID); ok && n > max {
			max = n
		}
	}
	return max
}
