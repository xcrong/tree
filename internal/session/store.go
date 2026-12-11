// Package session 追加的持久化：~/.local/share/tree/threads/<th_ID>/。
// 一个会话一个目录：meta.json 存会话头（除 Messages 外全量），
// thread.jsonl 存消息流（每行一个 Message，只追加不重写）。
// 目录 0700、文件 0600；meta.json 原子写（tmp+rename），
// thread.jsonl O_APPEND 追加写（Sync+0600）。
// 唯一的重写入口是 TruncateThreadMessages（Revert 截断的显式压实），
// 正常写入路径只有 Save*Meta（重写小 meta）与 Append（追加消息）。
package session

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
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
		return fmt.Errorf("建会话目录失败: %w", err)
	}
	return nil
}

// threadHeader 是 meta.json 的形状：除 Messages 外全量
// （Children/Kind/Verdict/Diff/Usage/Draft 都在内，Diff 按 JSON base64 存）。
// Thread 与 SubThread 共用同一落盘形状：Thread 的 ParentThreadID 为空，
// SubThread 的 Children 为空。旧盘无 Usage/Draft 键时回零值。
type threadHeader struct {
	ID             string
	BranchID       string
	ParentThreadID string
	Children       []string
	Kind           ThreadKind
	Title          string
	Status         Status
	Summary        string
	Diff           []byte
	Verdict        string
	Workspaces     []Workspace
	ProviderID     string
	Model          string
	ThinkingEffort string
	Usage          Usage
	Draft          string
}

func headerOfThread(t Thread) threadHeader {
	return threadHeader{
		ID: t.ID, BranchID: t.BranchID, ParentThreadID: "",
		Children: t.Children,
		Kind:     t.Kind, Title: t.Title, Status: t.Status,
		Summary: t.Summary, Diff: t.Diff, Verdict: t.Verdict,
		Workspaces: t.Workspaces, ProviderID: t.ProviderID, Model: t.Model,
		ThinkingEffort: t.ThinkingEffort, Usage: t.Usage, Draft: t.Draft,
	}
}

func headerOfSubThread(s SubThread) threadHeader {
	return threadHeader{
		ID: s.ID, BranchID: s.BranchID, ParentThreadID: s.ParentThreadID,
		Kind: s.Kind, Title: s.Title, Status: s.Status,
		Summary: s.Summary, Diff: s.Diff, Verdict: s.Verdict,
		Workspaces: s.Workspaces, ProviderID: s.ProviderID, Model: s.Model,
		ThinkingEffort: s.ThinkingEffort, Usage: s.Usage, Draft: s.Draft,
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
		Draft: h.Draft,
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
		Draft: h.Draft,
	}
}

// validThreadID 校验会话 ID：拒空/超长/路径逃逸，且必须为 th_ 前缀。
// 至少拒 `.`/`..`/`..`子串/NUL 与 `/` `\`。
// 超长上限 128：防止超长文件名拖慢目录扫描。
func validThreadID(id string) error {
	if id == "" {
		return fmt.Errorf("会话 ID 为空")
	}
	if len(id) > 128 {
		return fmt.Errorf("会话 ID 过长 %q", id)
	}
	if !strings.HasPrefix(id, "th_") {
		return fmt.Errorf("会话 ID 非法 %q，必须 th_ 前缀", id)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("会话 ID 非法 %q", id)
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("会话 ID 非法 %q", id)
	}
	return nil
}

// threadDir 返回该会话的目录：storeDir/<th_ID>。
func threadDir(dir, id string) string {
	return filepath.Join(dir, id)
}

// atomicWriteFile tmp+rename 原子写单个小文件（0600），供 meta.json 用。
// tmp 建在目标同目录（同文件系统才可 rename）；写→改权限→Sync→关→rename。
// 失败返回 error，调用方只 warn 不崩业务；中途 tmp 只清不留。
func atomicWriteFile(td, name string, data []byte, id string) error {
	if err := ensureThreadsDir(td); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(td, name+".*.tmp")
	if err != nil {
		return fmt.Errorf("会话 %s 建临时文件失败: %w", id, err)
	}
	tmpName := tmp.Name()
	// CreateTemp 已是 0600；显式 Chmod 一次，防 umask/平台差异。
	if _, err := tmp.Write(data); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（写失败后故意忽略）", "thread", id, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（写失败后故意忽略）", "thread", id, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 写临时文件失败: %w", id, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（改权限失败后故意忽略）", "thread", id, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（改权限失败后故意忽略）", "thread", id, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 改权限失败: %w", id, err)
	}
	// 落盘顺序：tmp.Sync 落盘内容（崩溃防丢 rename），再 Close，再 rename。
	// 无 dir Sync：目录项持久性靠 OS/rename 原子性兜底，跨平台 portable 取舍；
	// 崩溃窗口内最多丢最后一次 Sync，由上层 Sync 重试补齐。
	if err := tmp.Sync(); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（Sync 失败后故意忽略）", "thread", id, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（Sync 失败后故意忽略）", "thread", id, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 同步临时文件失败: %w", id, err)
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（关文件失败后故意忽略）", "thread", id, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 关临时文件失败: %w", id, err)
	}
	if err := os.Rename(tmpName, filepath.Join(td, name)); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（rename 失败后故意忽略）", "thread", id, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 落盘失败: %w", id, err)
	}
	return nil
}

// SaveThreadMeta 重写该主会话的 meta.json（不碰 thread.jsonl 已有内容）。
// 空消息流也保证一个空 thread.jsonl 存在，目录形状恒为 meta.json + thread.jsonl。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveThreadMeta(dir string, t Thread) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	h := headerOfThread(t)
	if err := validThreadID(h.ID); err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("会话 %s 元数据编码失败: %w", h.ID, err)
	}
	raw = append(raw, '\n')
	td := threadDir(dir, h.ID)
	if err := atomicWriteFile(td, "meta.json", raw, h.ID); err != nil {
		return err
	}
	return ensureThreadFile(td, h.ID)
}

// SaveSubThreadMeta 重写该子会话的 meta.json，与 SaveThreadMeta 共用 th_ 序列与目录形状。
func SaveSubThreadMeta(dir string, s SubThread) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	h := headerOfSubThread(s)
	if err := validThreadID(h.ID); err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("会话 %s 元数据编码失败: %w", h.ID, err)
	}
	raw = append(raw, '\n')
	td := threadDir(dir, h.ID)
	if err := atomicWriteFile(td, "meta.json", raw, h.ID); err != nil {
		return err
	}
	return ensureThreadFile(td, h.ID)
}

// ensureThreadFile 会话目录下缺 thread.jsonl 即建空（0600），已有不碰。
func ensureThreadFile(td, id string) error {
	mp := filepath.Join(td, "thread.jsonl")
	if _, err := os.Stat(mp); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("会话 %s 消息流状态检查失败: %w", id, err)
	}
	f, err := os.OpenFile(mp, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("会话 %s 消息流建空失败: %w", id, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("会话 %s 消息流建空关闭失败: %w", id, err)
	}
	return nil
}

// AppendThreadMessages 把一批 Message 追加到 thread.jsonl 尾部（O_APPEND，只追加不重写）。
// 空批次直接 nil；目录不存在即建（0700），文件不存在即建（0600）。
// 失败返回 error，调用方只 warn 不崩业务（计数不推进，下次 save 重试补齐）。
func AppendThreadMessages(dir, id string, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	td := threadDir(dir, id)
	if err := ensureThreadsDir(td); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(td, "thread.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("会话 %s 消息文件打开失败: %w", id, err)
	}
	bw := bufio.NewWriter(f)
	var werr error
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			werr = fmt.Errorf("会话 %s 消息 %d 编码失败: %w", id, i, merr)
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
	if cerr := f.Close(); cerr != nil && werr == nil {
		werr = fmt.Errorf("会话 %s 消息文件关闭失败: %w", id, cerr)
	}
	if werr != nil {
		return werr
	}
	return nil
}

// RewriteThreadMessages 全量重写 thread.jsonl（压缩的唯一重写入口）：
// 把 msgs 原样落盘，调用方须持有 engine 锁做并发串行。
// dir 空/ID 非法直接报错；msgs 为空即清空为 0 条。
func RewriteThreadMessages(dir, id string, msgs []Message) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	var sb strings.Builder
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return fmt.Errorf("会话 %s 消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	return atomicWriteFile(threadDir(dir, id), "thread.jsonl", []byte(sb.String()), id)
}

// SaveSnapshot 把当前消息流原样另存为 snapshots/<id>/<timestamp>.jsonl，返回落盘路径。
// 与 thread.jsonl 完全分离：只新增归档文件，不碰会话主消息流，调用方自行决定是否截断。
// dir 空/ID 非法直接报错；时间戳带纳秒，避免同一会话连续快照撞名。
func SaveSnapshot(dir, id string, msgs []Message) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return "", err
	}
	var sb strings.Builder
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return "", fmt.Errorf("会话 %s 快照消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + ".jsonl"
	sd := filepath.Join(dir, "snapshots", id)
	if err := atomicWriteFile(sd, name, []byte(sb.String()), id); err != nil {
		return "", err
	}
	return filepath.Join(sd, name), nil
}

// TruncateThreadMessages 把 thread.jsonl 重写为前 keep 条（Revert 截断的显式压实）。
// 这是消息流唯一的重写入口；正常写入路径只追加。keep 越界报错。
// 文件缺失视为 0 条（keep==0 即 nil，keep>0 报错）。
func TruncateThreadMessages(dir, id string, keep int) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	if keep < 0 {
		return fmt.Errorf("会话 %s 截断 keep %d 非法", id, keep)
	}
	td := threadDir(dir, id)
	msgs, err := readThreadMessages(td, id)
	if err != nil {
		return err
	}
	if keep > len(msgs) {
		return fmt.Errorf("会话 %s 截断 keep %d 越界（现行 %d）", id, keep, len(msgs))
	}
	if keep == len(msgs) {
		return nil
	}
	var sb strings.Builder
	for i := 0; i < keep; i++ {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return fmt.Errorf("会话 %s 消息 %d 编码失败: %w", id, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	return atomicWriteFile(td, "thread.jsonl", []byte(sb.String()), id)
}

// readThreadMessages 读会话目录下 thread.jsonl：每行一个 Message。
// 文件缺失视为 0 条（nil,nil）；坏行只 warn 跳过该行；读失败返回 error。
func readThreadMessages(td, id string) ([]Message, error) {
	f, err := os.Open(filepath.Join(td, "thread.jsonl"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("会话 %s 消息流读失败: %w", id, err)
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
			slog.Warn("会话消息行损坏已跳过", "thread", id, "msgs", len(msgs), "err", uerr.Error())
			continue
		}
		msgs = append(msgs, m)
	}
	if serr := sc.Err(); serr != nil {
		return nil, fmt.Errorf("会话 %s 消息流读失败: %w", id, serr)
	}
	return msgs, nil
}

// loadOne 读单个会话目录：meta.json + thread.jsonl。
// 无 meta 即无此会话（旧扁平文件不读不迁）；meta 坏/ID 与目录名不符则整目录跳过。
func loadOne(dir, id string) (threadHeader, []Message, bool) {
	if err := validThreadID(id); err != nil {
		slog.Warn("会话 ID 非法，整目录跳过", "thread", id)
		return threadHeader{}, nil, false
	}
	td := threadDir(dir, id)
	mraw, err := os.ReadFile(filepath.Join(td, "meta.json"))
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("会话元数据读失败，整目录跳过", "thread", id, "err", err.Error())
		}
		return threadHeader{}, nil, false
	}
	var h threadHeader
	if uerr := json.Unmarshal(mraw, &h); uerr != nil || h.ID == "" {
		msg := ""
		if uerr != nil {
			msg = uerr.Error()
		}
		slog.Warn("会话元数据损坏，整目录跳过", "thread", id, "err", msg)
		return threadHeader{}, nil, false
	}
	if h.ID != id {
		slog.Warn("会话目录名与元数据 ID 不符，整目录跳过", "dir", id, "id", h.ID)
		return threadHeader{}, nil, false
	}
	msgs, err := readThreadMessages(td, id)
	if err != nil {
		slog.Warn("会话消息流读失败，整目录跳过", "thread", id, "err", err.Error())
		return threadHeader{}, nil, false
	}
	return h, msgs, true
}

// LoadAll 读 dir 下全部 th_*/ 会话目录，按 th_N 数字序排。
// 非目录条目一律忽略（旧扁平 th_*.jsonl 不读不迁）；非 th_ 前缀目录跳过。
// 目录不存在=首次启动，返回空不报错。
// 收录后做 Children 清洗：去重+剔除自环+剪掉 dangling（指向不存在子会话的边），
// 防环/脏边导致 cancelDFS 栈溢出或侧栏挂空。
func LoadAll(dir string) ([]Thread, []SubThread, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("读会话目录失败: %w", err)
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
	// Children 清洗：建子会话存在集，先去重+剔自环，再剪 dangling。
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
				slog.Warn("会话 Children 指向缺失子会话已剪枝", "thread", threads[i].ID, "child", cid)
				continue
			}
			kept = append(kept, cid)
		}
		threads[i].Children = kept
	}
	sort.Slice(threads, func(i, j int) bool {
		ni, oki := ThreadNum(threads[i].ID)
		nj, okj := ThreadNum(threads[j].ID)
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return threads[i].ID < threads[j].ID
	})
	sort.Slice(subs, func(i, j int) bool {
		ni, oki := ThreadNum(subs[i].ID)
		nj, okj := ThreadNum(subs[j].ID)
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return subs[i].ID < subs[j].ID
	})
	return threads, subs, nil
}

// DeleteThreadDir 删 threads/<id>/ 整目录：删除会话的落盘（meta.json + thread.jsonl）。
// 不存在视为已删，返回 nil（幂等，重试不报错）；
// ID 非法拒绝（与 SaveThreadMeta 同口径 validThreadID，防路径逃逸）。
func DeleteThreadDir(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	if err := os.RemoveAll(threadDir(dir, id)); err != nil {
		return fmt.Errorf("会话 %s 删盘失败: %w", id, err)
	}
	return nil
}

// ---------- 项目筐落盘：storeDir 下 br_*.json（单对象 JSON，非 jsonl） ----------

// branchFile 是项目筐的落盘形状：绑定单文件夹 + Thread ID，不跑 LLM。
type branchFile struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	ThreadIDs  []string    `json:"threadIds"`
	Workspaces []Workspace `json:"workspaces,omitempty"`
}

// validBranchID 校验项目 ID：拒空/超长/路径逃逸，且必须为 br_ 前缀
// （与 th_ 会话目录互斥，LoadAll 只收 th_ 前缀目录，互不干扰）。
func validBranchID(id string) error {
	if id == "" {
		return fmt.Errorf("项目 ID 为空")
	}
	if len(id) > 128 {
		return fmt.Errorf("项目 ID 过长 %q", id)
	}
	if !strings.HasPrefix(id, "br_") {
		return fmt.Errorf("项目 ID 非法 %q，必须 br_ 前缀", id)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("项目 ID 非法 %q", id)
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("项目 ID 非法 %q", id)
	}
	return nil
}

// SaveBranch 全量重写该项目的 br_<n>.json（tmp+rename 原子写，0600）。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveBranch(dir string, b Branch) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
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
	ws := make([]Workspace, 0, len(b.Workspaces))
	for _, w := range b.Workspaces {
		ws = append(ws, Workspace{
			Path: w.Path, Repo: w.Repo,
			Scope:    append([]string(nil), w.Scope...),
			ReadOnly: w.ReadOnly,
		})
	}
	raw, err := json.Marshal(branchFile{ID: b.ID, Title: b.Title, ThreadIDs: ids, Workspaces: ws})
	if err != nil {
		return fmt.Errorf("项目 %s 编码失败: %w", b.ID, err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, b.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("项目 %s 建临时文件失败: %w", b.ID, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("项目临时文件关闭失败（写失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("项目临时文件清理失败（写失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("项目 %s 写临时文件失败: %w", b.ID, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("项目临时文件关闭失败（改权限失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("项目临时文件清理失败（改权限失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("项目 %s 改权限失败: %w", b.ID, err)
	}
	if err := tmp.Sync(); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("项目临时文件关闭失败（Sync 失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("项目临时文件清理失败（Sync 失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("项目 %s 同步临时文件失败: %w", b.ID, err)
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("项目临时文件清理失败（关文件失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("项目 %s 关临时文件失败: %w", b.ID, err)
	}
	dst := filepath.Join(dir, b.ID+".json")
	if err := os.Rename(tmpName, dst); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("项目临时文件清理失败（rename 失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("项目 %s 落盘失败: %w", b.ID, err)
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
		return nil, fmt.Errorf("读项目目录失败: %w", err)
	}
	var out []Branch
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !strings.HasPrefix(e.Name(), "br_") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			slog.Warn("项目快照读失败已跳过", "file", e.Name(), "err", rerr.Error())
			continue
		}
		var bf branchFile
		if uerr := json.Unmarshal(raw, &bf); uerr != nil || bf.ID == "" {
			msg := ""
			if uerr != nil {
				msg = uerr.Error()
			}
			slog.Warn("项目文件损坏已跳过", "file", e.Name(), "err", msg)
			continue
		}
		if want := bf.ID + ".json"; e.Name() != want {
			slog.Warn("项目文件名与头 ID 不符已跳过", "file", e.Name(), "id", bf.ID)
			continue
		}
		if verr := validBranchID(bf.ID); verr != nil {
			slog.Warn("项目 ID 非法已跳过", "file", e.Name(), "id", bf.ID)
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
				slog.Warn("项目 ThreadIDs 指向缺失会话已剪枝", "branch", bf.ID, "thread", tid)
				continue
			}
			kept = append(kept, tid)
		}
		wscopy := make([]Workspace, 0, len(bf.Workspaces))
		for _, w := range bf.Workspaces {
			wscopy = append(wscopy, Workspace{
				Path: w.Path, Repo: w.Repo,
				Scope:    append([]string(nil), w.Scope...),
				ReadOnly: w.ReadOnly,
			})
		}
		out = append(out, Branch{ID: bf.ID, Title: bf.Title, ThreadIDs: kept, Workspaces: wscopy})
	}
	sort.Slice(out, func(i, j int) bool {
		ni, oki := BranchNum(out[i].ID)
		nj, okj := BranchNum(out[j].ID)
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// DeleteBranchFile 删 <id>.json：删除项目的落盘文件。
// 文件不存在视为已删（幂等）；ID 非法拒绝（防路径逃逸）。
func DeleteBranchFile(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validBranchID(id); err != nil {
		return err
	}
	p := filepath.Join(dir, id+".json")
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("项目 %s 删盘失败: %w", id, err)
	}
	return nil
}

// BranchNum 解析 br_N 的 N；非 br_ 前缀/数字非法返回 false。
func BranchNum(id string) (int, bool) {
	s, ok := strings.CutPrefix(id, "br_")
	if !ok || s == "" {
		return -1, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return -1, false
	}
	return n, true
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
	s, ok := strings.CutPrefix(id, "th_")
	if !ok || s == "" {
		return -1, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return -1, false
	}
	return n, true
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
