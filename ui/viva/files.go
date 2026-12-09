// 中央工作区文件 tab（默认）：active 分支 Workspaces[0]（DefaultCWD）的真文件。
// 文件列表按 ModTime 倒序（最近改动优先），默认选中首个；Diff 非空则同时亮出改动区
// （codeeditor.DiffView 看 Diff 文本，右侧按 Workspace.ReadOnly）；无文件无改动时走 empty.View。
// 切分支经 Page 首 syncActiveFile 换文件（复用 feeds 口径 + 新增 files[branchID]，不另调 Engine）。
package viva

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/ui/empty"
)

// fileState 是单分支的工作区文件快照：Dir 取 Workspaces[0].Path，Path 为选中文件
// （默认最近改动首个），Content 为其缓存文本，DiffText 取 Branch.Diff 原样。
// ShowDiff 不另存态：HasDiff && DiffText 非空即同时亮改动区（默认打开它）。
// List/DiffDisplay/DiffUnified/DiffResult 是 syncActiveFile/selectFile 填好的缓存，
// fileView 只读 ent，不每帧 ReadDir/ReadFile/DiffCodeLines（空闲不画）。
type fileState struct {
	Dir         string
	Path        string
	ReadOnly    bool
	HasDiff     bool
	DiffText    string
	Content     string
	List        []string                  // 目录常规文件全路径缓存（ModTime 倒序），fileView 只读
	DiffDisplay string                    // Diff 可读文本（审计 JSON→name+args，unified 原样），fileView 只读
	DiffUnified bool                      // DiffText 是否真 unified diff（---/+++/@@ 开头），决定 DiffView vs View
	DiffResult  components.CodeDiffResult // 真 unified 时的对齐结果缓存，fileView 只赋值不计算
}

// auditDiff 是 Engine 写审计 JSON 口径 {call_id,name,args,at}（见 loop.go runTools）。
type auditDiff struct {
	CallID string `json:"call_id"`
	Name   string `json:"name"`
	Args   string `json:"args"`
	At     string `json:"at"`
}

// listWorkspaceFiles 列出目录下常规文件（全路径），按 ModTime 倒序，失败/空目录回空。
// 只收常规文件：跳点文件（.git/.DS_Store 等，至少点开头全跳）与目录/非 Regular。
// 只读展示用，调用方缓存进 fileState.List（page 首 sync 一次，fileView 只读）。
func listWorkspaceFiles(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type scored struct {
		path string
		mod  int64
	}
	var out []scored
	for _, e := range entries {
		name := e.Name()
		// 点文件全跳（.git/.DS_Store 等不进 tab，避免 .git 当按钮）。
		if strings.HasPrefix(name, ".") {
			continue
		}
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info == nil {
			continue
		}
		// 只收常规文件（fifo/socket/device/symlink 非常规不收）。
		if !info.Mode().IsRegular() {
			continue
		}
		full := filepath.Join(dir, name)
		out = append(out, scored{path: full, mod: info.ModTime().UnixNano()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].mod != out[j].mod {
			return out[i].mod > out[j].mod
		}
		return out[i].path < out[j].path
	})
	res := make([]string, 0, len(out))
	for _, s := range out {
		res = append(res, s.path)
	}
	return res
}

// isUnifiedDiff 是否真 unified diff：去空后以 ---/+++/@@/diff\ --git 开头才算，
// 审计 JSON 即使含换行也不算（走纯文本 View，不调 DiffCodeLines）。
func isUnifiedDiff(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "---") || strings.HasPrefix(t, "+++") ||
		strings.HasPrefix(t, "@@") || strings.HasPrefix(t, "diff --git")
}

// renderDiffDisplay 把 DiffText 转可读文本：先试审计 JSON {call_id,name,args,at}，
// 成功则渲染 name + args（args 若是 JSON 再 pretty），失败才原样。
// 返回 display（可读文本）与 isUnified（是否真 unified，决定 DiffView vs View）。
func renderDiffDisplay(diffText string) (string, bool) {
	if isUnifiedDiff(diffText) {
		return diffText, true
	}
	t := strings.TrimSpace(diffText)
	if t == "" {
		return "", false
	}
	var a auditDiff
	if err := json.Unmarshal([]byte(t), &a); err == nil && (a.Name != "" || a.Args != "" || a.CallID != "") {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = "tool"
		}
		var sb strings.Builder
		sb.WriteString(name)
		if strings.TrimSpace(a.CallID) != "" {
			sb.WriteString(" · " + strings.TrimSpace(a.CallID))
		}
		if strings.TrimSpace(a.At) != "" {
			sb.WriteString(" · " + strings.TrimSpace(a.At))
		}
		sb.WriteString("\n")
		args := strings.TrimSpace(a.Args)
		if args != "" {
			var v any
			if jerr := json.Unmarshal([]byte(args), &v); jerr == nil {
				if pretty, perr := json.MarshalIndent(v, "", "  "); perr == nil {
					args = string(pretty)
				}
			}
			sb.WriteString(args)
		}
		return sb.String(), false
	}
	return diffText, false
}

// refreshDiffCache 按 DiffText 重算 DiffDisplay/Unified/Result（sync 内调，fileView 只读）。
func refreshDiffCache(ent *fileState) {
	display, unified := renderDiffDisplay(ent.DiffText)
	ent.DiffDisplay = display
	ent.DiffUnified = unified
	if unified {
		ent.DiffResult = components.DiffCodeLines("", display)
	} else {
		ent.DiffResult = components.CodeDiffResult{}
	}
}

// displayFilePath 文件路径展示短径：优先相对 dir（filepath.Rel），
// 失败回退 ~缩写/尾两级（displayPath）；逻辑仍用绝对全路径，只展示层调用。
func displayFilePath(dir, show string) string {
	show = strings.TrimSpace(show)
	if show == "" {
		return displayPath(dir)
	}
	if strings.TrimSpace(dir) != "" {
		if rel, err := filepath.Rel(dir, show); err == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
			parts := strings.Split(rel, string(os.PathSeparator))
			if len(parts) > 3 {
				return "…" + string(os.PathSeparator) + filepath.Join(parts[len(parts)-2:]...)
			}
			return rel
		}
	}
	return displayPath(show)
}

// activeBranchView 取 active 分支行拷贝（page 只读）。
func (m *Model) activeBranchView() (BranchView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.branches {
		if b.ID == m.branchID {
			return b, true
		}
	}
	return BranchView{}, false
}

// activeFileEntry 取 active 分支的文件快照拷贝（page 只读）。
func (m *Model) activeFileEntry() fileState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files != nil {
		if ent, ok := m.files[m.branchID]; ok {
			return ent
		}
	}
	return fileState{}
}

// fileEntryFor 从 BranchView 拼文件元数据（Dir/ReadOnly/HasDiff/DiffText），不碰 Path/Content。
func fileEntryFor(bv BranchView) fileState {
	dir := bv.WorkspacePath
	ro := false
	if len(bv.WS) > 0 {
		if bv.WS[0].Path != "" {
			dir = bv.WS[0].Path
		}
		ro = bv.WS[0].ReadOnly
	}
	return fileState{Dir: dir, ReadOnly: ro, HasDiff: bv.HasDiff, DiffText: bv.DiffText}
}

// syncActiveFile 在 Page 首（UI 线程）把文件快照对齐到 branchID：
// 缺项即按 active 行建元数据并默认选中最近改动首文件（读盘一次缓存，后续帧不再读盘）；
// 已有选中即保留（切分支回来仍是上次选的文件）；Dir 搬家则重置选中。
// 与 syncActiveFeed 同帧先后调，三者（文件/记录/气泡）一起换。
// List/Content/DiffDisplay 全是缓存：fileView 只读 ent，不每帧 ReadDir/ReadFile/DiffCodeLines。
func (m *Model) syncActiveFile() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.branchID == "" {
		return
	}
	if m.files == nil {
		m.files = map[string]fileState{}
	}
	var bv *BranchView
	for i := range m.branches {
		if m.branches[i].ID == m.branchID {
			bv = &m.branches[i]
			break
		}
	}
	if bv == nil {
		return
	}
	meta := fileEntryFor(*bv)
	ent, ok := m.files[m.branchID]
	if !ok {
		ent = meta
		ent.List = listWorkspaceFiles(ent.Dir)
		refreshDiffCache(&ent)
		if len(ent.List) > 0 {
			ent.Path = ent.List[0]
			if data, rerr := os.ReadFile(ent.Path); rerr == nil {
				ent.Content = string(data)
			} else {
				ent.Content = ""
			}
		}
		m.files[m.branchID] = ent
		return
	}
	if ent.Dir != meta.Dir {
		ent.Dir = meta.Dir
		ent.Path = ""
		ent.Content = ""
		ent.List = nil
	}
	ent.ReadOnly = meta.ReadOnly
	ent.HasDiff = meta.HasDiff
	if ent.DiffText != meta.DiffText || (strings.TrimSpace(meta.DiffText) != "" && strings.TrimSpace(ent.DiffDisplay) == "") {
		ent.DiffText = meta.DiffText
		refreshDiffCache(&ent)
	} else {
		ent.DiffText = meta.DiffText
	}
	// List 只在从未列过时列一次（nil 区分“未列”与“列过但空”），后续帧只读缓存。
	if ent.List == nil {
		ent.List = listWorkspaceFiles(ent.Dir)
	}
	if ent.Path == "" {
		// 首选最近改动：List 已按 ModTime 倒序，首个即最新。
		// Diff 非空不改选中文件，只决定视图是否亮改动区（默认打开它）。
		if len(ent.List) > 0 {
			ent.Path = ent.List[0]
			if data, rerr := os.ReadFile(ent.Path); rerr == nil {
				ent.Content = string(data)
			} else {
				ent.Content = ""
			}
		} else {
			ent.Path = ""
			ent.Content = ""
		}
	}
	m.files[m.branchID] = ent
}

// selectFile 切本分支的选中文件（中央文件行/侧栏角标点哪改哪，UI 线程同步读盘）。
// 同步填 List 缓存（fileView 只读），Content 本次读盘缓存，后续帧不再读盘。
func (m *Model) selectFile(branchID, path string) {
	path = strings.TrimSpace(path)
	if branchID == "" || path == "" {
		return
	}
	data, rerr := os.ReadFile(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[string]fileState{}
	}
	ent := m.files[branchID]
	ent.Path = path
	if rerr == nil {
		ent.Content = string(data)
	} else {
		ent.Content = ""
	}
	if ent.List == nil && strings.TrimSpace(ent.Dir) != "" {
		ent.List = listWorkspaceFiles(ent.Dir)
	}
	if strings.TrimSpace(ent.DiffText) != "" && strings.TrimSpace(ent.DiffDisplay) == "" {
		refreshDiffCache(&ent)
	}
	// 选中不在缓存里（新建文件）则补首位，保证按钮行可见且身份稳定。
	found := false
	for _, p := range ent.List {
		if p == path {
			found = true
			break
		}
	}
	if !found {
		ent.List = append([]string{path}, ent.List...)
	}
	m.files[branchID] = ent
}

// fileView 画中央文件 tab：文件行（最近改动优先，最多 6 个按钮）+ 路径行 +
// 改动区（HasDiff && DiffText 非空时审计可读/真 unified DiffView）+ 文件区（codeeditor.View）。
// 无文件无改动时走 empty.View（带引导）。读写只体现在 Snapshot.ReadOnly（IME 实窗未验）。
// 全帧只读 ent 缓存（List/Content/DiffDisplay），不做 ReadDir/ReadFile/DiffCodeLines。
func (m *Model) fileView(c ui.C) {
	bv, _ := m.activeBranchView()
	ent := m.activeFileEntry()
	dir := ent.Dir
	if dir == "" {
		dir = bv.WorkspacePath
	}
	list := ent.List
	hasDiff := ent.HasDiff && strings.TrimSpace(ent.DiffText) != ""
	if strings.TrimSpace(dir) == "" || (len(list) == 0 && !hasDiff) {
		guide := displayPath(dir)
		if strings.TrimSpace(guide) == "" {
			guide = "工作区"
		}
		empty.View(c, empty.Spec{
			Title:       "暂无工作区文件",
			Description: "在下方输入继续对话，或往 " + guide + " 里放文件后点侧栏分支行刷新",
		}, nil).Grow(1)
		return
	}
	ui.Column(c).Grow(1).FillWidth().Gap(spaceGap).Children(func() {
		// 文件行：最近改动优先，最多 6 个，超了截断提示（Row 不换行，防 layout 溢出）。
		// Key 用全路径稳定身份（禁 KeyInt(i) 漂移，删/增文件后不错行）。
		if len(list) > 1 {
			ui.Row(c).FillWidth().Gap(spaceGap).Items(ui.Center).Children(func() {
				ui.Text(c, "文件").FontSize(fontAux).Muted()
				n := len(list)
				if n > 6 {
					n = 6
				}
				for i := 0; i < n; i++ {
					p := list[i]
					name := filepath.Base(p)
					btn := ui.Button(c.Key("file-"+p), name).FontSize(fontAux).Disabled(p == ent.Path)
					if btn.Clicked() {
						m.selectFile(m.ActiveBranchID(), p)
					}
				}
				if len(list) > n {
					ui.Text(c, "…").FontSize(fontAux).Muted()
				}
			})
		}
		// 路径行：展示短径（相对 dir/~缩写/尾两级，Ellipsis + Grow 防溢出），
		// 逻辑仍用绝对全路径（ent.Path，仅展示层缩短，不泄露 /Users/...）。
		// 角标明读写（按 Workspace.ReadOnly）。
		ui.Row(c).FillWidth().Gap(spaceGap).Items(ui.Center).Children(func() {
			show := ent.Path
			if show == "" && len(list) > 0 {
				show = list[0]
			}
			if show == "" {
				show = dir
			}
			ui.Text(c, displayFilePath(dir, show)).FontSize(fontAux).Muted().Grow(1).Ellipsis()
			if ent.ReadOnly {
				ui.Badge(c, "只读").FontSize(fontAux)
			} else {
				ui.Badge(c, "可写").FontSize(fontAux)
			}
		})
		// 改动区：Diff 非空默认打开（与文件区同在，无需另切）。
		// 审计 JSON 先转可读（name + pretty args），真 unified 才调 DiffCodeLines，
		// 否则走 codeeditor.View 纯文本（原样 JSON 不进 Diff，避免双重编码刷屏）。
		if hasDiff {
			display := ent.DiffDisplay
			unified := ent.DiffUnified
			if strings.TrimSpace(display) == "" && strings.TrimSpace(ent.DiffText) != "" {
				// 迁移兼容：老快照无缓存时本帧算一次（纯内存，无磁盘 IO），下次 sync 即缓存。
				display, unified = renderDiffDisplay(ent.DiffText)
			}
			if unified {
				d := m.fileDiff
				if d != nil {
					if len(ent.DiffResult.Rows) > 0 {
						d.Snapshot.Result = ent.DiffResult
					} else {
						d.Snapshot.Result = components.DiffCodeLines("", display)
					}
					d.Snapshot.Value = display
					d.Snapshot.ReadOnly = ent.ReadOnly
					codeeditor.DiffView(c, "改动", d).Grow(1).MaxHeight(180).FillWidth()
				}
			} else if pd := m.fileDiffPlain; pd != nil {
				pd.Snapshot.Value = display
				pd.Snapshot.ReadOnly = ent.ReadOnly
				pd.Snapshot.Wrap = true
				pd.Snapshot.LineNumbers = false
				if strings.TrimSpace(display) == "" {
					pd.Snapshot.Placeholder = "无改动描述"
				} else {
					pd.Snapshot.Placeholder = ""
				}
				codeeditor.View(c, "改动", pd).Grow(1).MaxHeight(180).FillWidth()
			}
		}
		// 文件区：真文件内容（ent.Content 缓存，只读），只读按 Workspace.ReadOnly。
		ed := m.fileEditor
		if ed == nil {
			return
		}
		content := ent.Content
		ed.Snapshot.Value = content
		ed.Snapshot.ReadOnly = ent.ReadOnly
		ed.Snapshot.Wrap = true
		ed.Snapshot.LineNumbers = true
		if strings.TrimSpace(content) == "" {
			ed.Snapshot.Placeholder = "空文件：在下方输入继续对话"
		} else {
			ed.Snapshot.Placeholder = ""
		}
		codeeditor.View(c, "文件", ed).Grow(1).FillWidth()
	})
}
