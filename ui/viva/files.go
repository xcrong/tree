// 中央工作区文件 tab（默认）：active 分支 Workspaces[0]（DefaultCWD）的真文件。
// 文件列表按 ModTime 倒序（最近改动优先），默认选中首个；Diff 非空则同时亮出改动区
// （codeeditor.DiffView 看 Diff 文本，右侧按 Workspace.ReadOnly）；无文件无改动时走 empty.View。
// 切分支经 Page 首 syncActiveFile 换文件（复用 feeds 口径 + 新增 files[branchID]，不另调 Engine）。
package viva

import (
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
type fileState struct {
	Dir      string
	Path     string
	ReadOnly bool
	HasDiff  bool
	DiffText string
	Content  string
}

// listWorkspaceFiles 列出目录下常规文件（全路径），按 ModTime 倒序，失败/空目录回空。
// 只读展示用，不写 model；page 每帧调只在重绘时走一次（空闲不画）。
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
		if e.IsDir() {
			continue
		}
		full := filepath.Join(dir, e.Name())
		mod := int64(0)
		if info, ierr := e.Info(); ierr == nil && info != nil {
			mod = info.ModTime().UnixNano()
		}
		out = append(out, scored{path: full, mod: mod})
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
	} else {
		if ent.Dir != meta.Dir {
			ent.Dir = meta.Dir
			ent.Path = ""
			ent.Content = ""
		}
		ent.ReadOnly = meta.ReadOnly
		ent.HasDiff = meta.HasDiff
		ent.DiffText = meta.DiffText
	}
	if ent.Path == "" {
		// 首选最近改动：ReadDir 已按 ModTime 倒序，首个即最新。
		// Diff 非空不改选中文件，只决定视图是否亮改动区（默认打开它）。
		list := listWorkspaceFiles(ent.Dir)
		if len(list) > 0 {
			ent.Path = list[0]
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
	m.files[branchID] = ent
}

// fileView 画中央文件 tab：文件行（最近改动优先，最多 6 个按钮）+ 路径行 +
// 改动区（HasDiff && DiffText 非空时 codeeditor.DiffView）+ 文件区（codeeditor.View）。
// 无文件无改动时走 empty.View（带引导）。读写只体现在 Snapshot.ReadOnly（IME 实窗未验）。
func (m *Model) fileView(c ui.C) {
	bv, _ := m.activeBranchView()
	ent := m.activeFileEntry()
	dir := ent.Dir
	if dir == "" {
		dir = bv.WorkspacePath
	}
	list := listWorkspaceFiles(dir)
	hasDiff := ent.HasDiff && strings.TrimSpace(ent.DiffText) != ""
	if strings.TrimSpace(dir) == "" || (len(list) == 0 && !hasDiff) {
		guide := dir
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
					btn := ui.Button(c.KeyInt(i), name).FontSize(fontAux).Disabled(p == ent.Path)
					if btn.Clicked() {
						m.selectFile(m.ActiveBranchID(), p)
					}
				}
				if len(list) > n {
					ui.Text(c, "…").FontSize(fontAux).Muted()
				}
			})
		}
		// 路径行：Ellipsis + Grow 防长路径溢出；角标明读写（按 Workspace.ReadOnly）。
		ui.Row(c).FillWidth().Gap(spaceGap).Items(ui.Center).Children(func() {
			show := ent.Path
			if show == "" && len(list) > 0 {
				show = list[0]
			}
			if show == "" {
				show = dir
			}
			ui.Text(c, show).FontSize(fontAux).Muted().Grow(1).Ellipsis()
			if ent.ReadOnly {
				ui.Badge(c, "只读").FontSize(fontAux)
			} else {
				ui.Badge(c, "可写").FontSize(fontAux)
			}
		})
		// 改动区：Diff 非空默认打开（与文件区同在，无需另切）。
		if hasDiff {
			d := m.fileDiff
			if d != nil {
				d.Snapshot.Result = components.DiffCodeLines("", ent.DiffText)
				d.Snapshot.Value = ent.DiffText
				d.Snapshot.ReadOnly = ent.ReadOnly
				codeeditor.DiffView(c, "改动", d).Height(180).FillWidth()
			}
		}
		// 文件区：真文件内容，只读按 Workspace.ReadOnly。
		ed := m.fileEditor
		if ed == nil {
			return
		}
		content := ent.Content
		if ent.Path == "" && len(list) > 0 {
			if data, rerr := os.ReadFile(list[0]); rerr == nil {
				content = string(data)
			}
		}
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
