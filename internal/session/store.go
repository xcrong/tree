// Package session 追加的持久化：~/.local/share/tree/threads/<id>.jsonl。
// 一个会话一个 JSONL 文件：第一行会话头，后面每行一个 Message（一行一 JSON）。
// 目录 0700、文件 0600。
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

// ensureThreadsDir 建目录（0700）。
func ensureThreadsDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("建会话目录失败: %w", err)
	}
	return nil
}

// threadHeader 是 jsonl 第一行的会话头：除 Messages 外全量
// （Children/Kind/Verdict/Diff/Usage 都在内，Diff 按 JSON base64 存）。
// Thread 与 SubThread 共用同一落盘形状：Thread 的 ParentThreadID 为空，
// SubThread 的 Children 为空。旧盘无 Usage 键时回 0，不做迁移。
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
	Usage          Usage
}

func headerOfThread(t Thread) threadHeader {
	return threadHeader{
		ID: t.ID, BranchID: t.BranchID, ParentThreadID: "",
		Children: t.Children,
		Kind:     t.Kind, Title: t.Title, Status: t.Status,
		Summary: t.Summary, Diff: t.Diff, Verdict: t.Verdict,
		Workspaces: t.Workspaces, ProviderID: t.ProviderID, Model: t.Model,
		Usage: t.Usage,
	}
}

func headerOfSubThread(s SubThread) threadHeader {
	return threadHeader{
		ID: s.ID, BranchID: s.BranchID, ParentThreadID: s.ParentThreadID,
		Kind: s.Kind, Title: s.Title, Status: s.Status,
		Summary: s.Summary, Diff: s.Diff, Verdict: s.Verdict,
		Workspaces: s.Workspaces, ProviderID: s.ProviderID, Model: s.Model,
		Usage: s.Usage,
	}
}

func (h threadHeader) thread(msgs []Message) Thread {
	return Thread{
		ID: h.ID, BranchID: h.BranchID,
		Kind: h.Kind, Title: h.Title, Status: h.Status,
		Messages: msgs,
		Summary:  h.Summary, Diff: h.Diff, Verdict: h.Verdict,
		Workspaces: h.Workspaces, Children: h.Children,
		ProviderID: h.ProviderID, Model: h.Model, Usage: h.Usage,
	}
}

func (h threadHeader) subThread(msgs []Message) SubThread {
	return SubThread{
		ID: h.ID, BranchID: h.BranchID, ParentThreadID: h.ParentThreadID,
		Kind: h.Kind, Title: h.Title, Status: h.Status,
		Messages: msgs,
		Summary:  h.Summary, Diff: h.Diff, Verdict: h.Verdict,
		Workspaces: h.Workspaces,
		ProviderID: h.ProviderID, Model: h.Model, Usage: h.Usage,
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

func saveThreadFile(dir string, h threadHeader, msgs []Message) error {
	if err := validThreadID(h.ID); err != nil {
		return err
	}
	if err := ensureThreadsDir(dir); err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("会话 %s 头编码失败: %w", h.ID, err)
	}
	var sb strings.Builder
	sb.Write(raw)
	sb.WriteByte('\n')
	for i := range msgs {
		mraw, merr := json.Marshal(msgs[i])
		if merr != nil {
			return fmt.Errorf("会话 %s 消息 %d 编码失败: %w", h.ID, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(dir, h.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("会话 %s 建临时文件失败: %w", h.ID, err)
	}
	tmpName := tmp.Name()
	// CreateTemp 已是 0600；显式 Chmod 一次，防 umask/平台差异。
	if _, err := tmp.WriteString(sb.String()); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（写失败后故意忽略）", "thread", h.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（写失败后故意忽略）", "thread", h.ID, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 写临时文件失败: %w", h.ID, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（改权限失败后故意忽略）", "thread", h.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（改权限失败后故意忽略）", "thread", h.ID, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 改权限失败: %w", h.ID, err)
	}
	// 落盘顺序：tmp.Sync 落盘内容（崩溃防丢 rename），再 Close，再 rename。
	// 无 dir Sync：目录项持久性靠 OS/rename 原子性兜底，跨平台 portable 取舍；
	// 崩溃窗口内最多丢最后一次 Sync，由上层 Sync 重试补齐。
	if err := tmp.Sync(); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("会话临时文件关闭失败（Sync 失败后故意忽略）", "thread", h.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（Sync 失败后故意忽略）", "thread", h.ID, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 同步临时文件失败: %w", h.ID, err)
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（关文件失败后故意忽略）", "thread", h.ID, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 关临时文件失败: %w", h.ID, err)
	}
	dst := filepath.Join(dir, h.ID+".jsonl")
	if err := os.Rename(tmpName, dst); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("会话临时文件清理失败（rename 失败后故意忽略）", "thread", h.ID, "err", rerr.Error())
		}
		return fmt.Errorf("会话 %s 落盘失败: %w", h.ID, err)
	}
	return nil
}

// SaveThread 全量重写该主会话的 jsonl：第一行会话头，后每行一个 Message。
// tmp+rename 原子写，文件 0600。变异后全量重写（简单可靠，不做增量追加锁）。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveThread(dir string, t Thread) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	return saveThreadFile(dir, headerOfThread(t), t.Messages)
}

// SaveSubThread 全量重写该子会话的 jsonl，与 SaveThread 共用 th_ 序列与目录。
func SaveSubThread(dir string, s SubThread) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	return saveThreadFile(dir, headerOfSubThread(s), s.Messages)
}

// LoadAll 读 dir 下全部 th_*.jsonl，按 th_N 数字序排。
// 非 th_ 前缀文件一律忽略（旧落盘不读不迁）。
// 目录不存在=首次启动，返回空不报错；按行读：坏消息行只 warn 跳过该行，
// 不整文件丢；头行坏/空文件/文件名与头 ID 不符才跳过整文件。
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
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if !strings.HasPrefix(e.Name(), "th_") {
			continue
		}
		h, msgs, ok := loadOne(filepath.Join(dir, e.Name()))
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

// loadOne 读单个 jsonl：首非空行=会话头，其余每行一个 Message。
// 坏消息行 warn 跳过该行；头行坏/读失败/空文件/文件名与头 ID 不符则整文件跳过（ok=false）。
func loadOne(path string) (threadHeader, []Message, bool) {
	name := filepath.Base(path)
	f, err := os.Open(path)
	if err != nil {
		slog.Warn("会话快照读失败已跳过", "file", name, "err", err.Error())
		return threadHeader{}, nil, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var h threadHeader
	var msgs []Message
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if first {
			first = false
			if uerr := json.Unmarshal([]byte(line), &h); uerr != nil || h.ID == "" {
				msg := ""
				if uerr != nil {
					msg = uerr.Error()
				}
				slog.Warn("会话头损坏，整文件跳过", "file", name, "err", msg)
				return threadHeader{}, nil, false
			}
			if want := h.ID + ".jsonl"; name != want {
				slog.Warn("会话文件名与头 ID 不符，整文件跳过", "file", name, "id", h.ID)
				return threadHeader{}, nil, false
			}
			if verr := validThreadID(h.ID); verr != nil {
				slog.Warn("会话 ID 非法，整文件跳过", "file", name, "id", h.ID)
				return threadHeader{}, nil, false
			}
			continue
		}
		var m Message
		if uerr := json.Unmarshal([]byte(line), &m); uerr != nil {
			slog.Warn("会话消息行损坏已跳过", "file", name, "msgs", len(msgs), "err", uerr.Error())
			continue
		}
		msgs = append(msgs, m)
	}
	if serr := sc.Err(); serr != nil {
		slog.Warn("会话文件读失败，整文件跳过", "file", name, "err", serr.Error())
		return threadHeader{}, nil, false
	}
	if first {
		slog.Warn("会话文件为空已跳过", "file", name)
		return threadHeader{}, nil, false
	}
	return h, msgs, true
}

// DeleteThreadFile 删 threads/<id>.jsonl：删除会话的落盘文件。
// 文件不存在视为已删，返回 nil（幂等，重试不报错）；
// ID 非法拒绝（与 SaveThread 同口径 validThreadID，防路径逃逸）。
func DeleteThreadFile(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validThreadID(id); err != nil {
		return err
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("会话 %s 删盘失败: %w", id, err)
	}
	return nil
}

// ---------- 项目筐落盘：storeDir 下 br_*.json（单对象 JSON，非 jsonl） ----------

// branchFile 是项目筐的落盘形状：只装 Thread ID，不跑 LLM。
type branchFile struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	ThreadIDs []string `json:"threadIds"`
}

// validBranchID 校验项目 ID：拒空/超长/路径逃逸，且必须为 br_ 前缀
// （与 th_ 会话序列互斥，LoadAll 按 th_ 前缀收会话，互不干扰）。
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
	raw, err := json.Marshal(branchFile{ID: b.ID, Title: b.Title, ThreadIDs: ids})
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
		out = append(out, Branch{ID: bf.ID, Title: bf.Title, ThreadIDs: kept})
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
