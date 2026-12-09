// Package session 追加的持久化：~/.local/share/tree/sessions/<id>.jsonl。
// 一个分支一个 JSONL 文件：第一行分支头，后面每行一个 Message（一行一 JSON）。
// 目录 0700、文件 0600（抄 internal/logging.Setup 的权限写法）。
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

// SessionsDir 返回 ~/.local/share/tree/sessions。
// 家目录取不到时回退 TempDir（同 internal/logging.Setup 的兜底），保证永不空返。
func SessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".local", "share", "tree", "sessions")
}

// ensureSessionsDir 建目录（0700）。
func ensureSessionsDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("建会话目录失败: %w", err)
	}
	return nil
}

// branchHeader 是 jsonl 第一行的分支头：除 Messages 外全量
// （Children/Kind/Verdict/Diff 都在内，Diff 按 JSON base64 存）。
type branchHeader struct {
	ID         string
	ParentID   string
	Children   []string
	Depth      int
	Kind       SessionKind
	Goal       string
	Status     Status
	Summary    string
	Diff       []byte
	Verdict    string
	Workspaces []Workspace
	ProviderID string
	Model      string
}

func headerOf(b Branch) branchHeader {
	return branchHeader{
		ID: b.ID, ParentID: b.ParentID, Children: b.Children,
		Depth: b.Depth, Kind: b.Kind, Goal: b.Goal, Status: b.Status,
		Summary: b.Summary, Diff: b.Diff, Verdict: b.Verdict,
		Workspaces: b.Workspaces, ProviderID: b.ProviderID, Model: b.Model,
	}
}

func (h branchHeader) branch(msgs []Message) Branch {
	return Branch{
		ID: h.ID, ParentID: h.ParentID, Children: h.Children,
		Depth: h.Depth, Kind: h.Kind, Goal: h.Goal, Status: h.Status,
		Messages: msgs,
		Summary:  h.Summary, Diff: h.Diff, Verdict: h.Verdict,
		Workspaces: h.Workspaces, ProviderID: h.ProviderID, Model: h.Model,
	}
}

// validBranchID 校验分支 ID：拒空/超长/路径逃逸。
// 允许白名单 br_<数字>|root，兼容历史；至少拒 `.`/`..`/`/` `\`/`..`子串/NUL。
// 超长上限 128：防止超长文件名拖慢目录扫描。
func validBranchID(id string) error {
	if id == "" {
		return fmt.Errorf("分支 ID 为空")
	}
	if len(id) > 128 {
		return fmt.Errorf("分支 ID 过长 %q", id)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return fmt.Errorf("分支 ID 非法 %q", id)
	}
	if strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("分支 ID 非法 %q", id)
	}
	return nil
}

// SaveBranch 全量重写该分支的 jsonl：第一行分支头，后每行一个 Message。
// tmp+rename 原子写，文件 0600。变异后全量重写（简单可靠，不做增量追加锁）。
// 失败返回 error，调用方只 warn 不崩业务。
func SaveBranch(dir string, b Branch) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validBranchID(b.ID); err != nil {
		return err
	}
	if err := ensureSessionsDir(dir); err != nil {
		return err
	}
	raw, err := json.Marshal(headerOf(b))
	if err != nil {
		return fmt.Errorf("分支 %s 头编码失败: %w", b.ID, err)
	}
	var sb strings.Builder
	sb.Write(raw)
	sb.WriteByte('\n')
	for i := range b.Messages {
		mraw, merr := json.Marshal(b.Messages[i])
		if merr != nil {
			return fmt.Errorf("分支 %s 消息 %d 编码失败: %w", b.ID, i, merr)
		}
		sb.Write(mraw)
		sb.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(dir, b.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("分支 %s 建临时文件失败: %w", b.ID, err)
	}
	tmpName := tmp.Name()
	// CreateTemp 已是 0600；显式 Chmod 一次，防 umask/平台差异。
	if _, err := tmp.WriteString(sb.String()); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("分支临时文件关闭失败（写失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("分支临时文件清理失败（写失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("分支 %s 写临时文件失败: %w", b.ID, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("分支临时文件关闭失败（改权限失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("分支临时文件清理失败（改权限失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("分支 %s 改权限失败: %w", b.ID, err)
	}
	// 落盘顺序：tmp.Sync 落盘内容（崩溃防丢 rename），再 Close，再 rename。
	// 无 dir Sync：目录项持久性靠 OS/rename 原子性兜底，跨平台 portable 取舍；
	// 崩溃窗口内最多丢最后一次 Sync，由上层 Sync 重试补齐。
	if err := tmp.Sync(); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("分支临时文件关闭失败（Sync 失败后故意忽略）", "branch", b.ID, "err", cerr.Error())
		}
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("分支临时文件清理失败（Sync 失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("分支 %s 同步临时文件失败: %w", b.ID, err)
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("分支临时文件清理失败（关文件失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("分支 %s 关临时文件失败: %w", b.ID, err)
	}
	dst := filepath.Join(dir, b.ID+".jsonl")
	if err := os.Rename(tmpName, dst); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			slog.Warn("分支临时文件清理失败（rename 失败后故意忽略）", "branch", b.ID, "err", rerr.Error())
		}
		return fmt.Errorf("分支 %s 落盘失败: %w", b.ID, err)
	}
	return nil
}

// LoadAll 读 dir 下全部 *.jsonl，按 br_N 数字序排。
// 目录不存在=首次启动，返回空不报错；按行读：坏消息行只 warn 跳过该行，
// 不整文件丢；头行坏/空文件/文件名与头 ID 不符才跳过整文件。
// 收录后做 Children 清洗：去重+剔除自环+剪掉 dangling（指向不存在分支的边），
// 防环/脏边导致 cancelDFS 栈溢出或侧栏挂空。
func LoadAll(dir string) ([]Branch, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读会话目录失败: %w", err)
	}
	var out []Branch
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if b, ok := loadOne(filepath.Join(dir, e.Name())); ok {
			out = append(out, b)
		}
	}
	// Children 清洗：建存在集，先去重+剔自环，再剪 dangling。
	present := make(map[string]bool, len(out))
	for _, b := range out {
		present[b.ID] = true
	}
	for i := range out {
		seen := make(map[string]bool, len(out[i].Children))
		kept := make([]string, 0, len(out[i].Children))
		for _, cid := range out[i].Children {
			if cid == out[i].ID {
				continue
			}
			if seen[cid] {
				continue
			}
			seen[cid] = true
			if !present[cid] {
				slog.Warn("会话 Children 指向缺失分支已剪枝", "branch", out[i].ID, "child", cid)
				continue
			}
			kept = append(kept, cid)
		}
		out[i].Children = kept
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

// loadOne 读单个 jsonl：首非空行=分支头，其余每行一个 Message。
// 坏消息行 warn 跳过该行；头行坏/读失败/空文件/文件名与头 ID 不符则整文件跳过（ok=false）。
func loadOne(path string) (Branch, bool) {
	name := filepath.Base(path)
	f, err := os.Open(path)
	if err != nil {
		slog.Warn("会话快照读失败已跳过", "file", name, "err", err.Error())
		return Branch{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var h branchHeader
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
				return Branch{}, false
			}
			if want := h.ID + ".jsonl"; name != want {
				slog.Warn("会话文件名与头 ID 不符，整文件跳过", "file", name, "id", h.ID)
				return Branch{}, false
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
		return Branch{}, false
	}
	if first {
		slog.Warn("会话文件为空已跳过", "file", name)
		return Branch{}, false
	}
	return h.branch(msgs), true
}

// DeleteBranchFile 删 sessions/<id>.jsonl：删除分支的落盘文件。
// 文件不存在视为已删，返回 nil（幂等，重试不报错）；
// ID 非法拒绝（与 SaveBranch 同口径 validBranchID，防路径逃逸）。
func DeleteBranchFile(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("会话目录为空")
	}
	if err := validBranchID(id); err != nil {
		return err
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("分支 %s 删盘失败: %w", id, err)
	}
	return nil
}

// BranchNum 解析 br_N 的 N；非 br_ 前缀/数字非法返回 false。
// 恢复时用它求 max(br_N) 置 idSeq；解析失败的 ID 不计入（idSeq 从 0 起，不崩）。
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

// MaxBranchNum 取最大 N；无有效 br_N 时返回 -1（调用方 idSeq 从 0 起）。
func MaxBranchNum(all []Branch) int {
	max := -1
	for _, b := range all {
		if n, ok := BranchNum(b.ID); ok && n > max {
			max = n
		}
	}
	return max
}
