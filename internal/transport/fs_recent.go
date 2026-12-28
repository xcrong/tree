package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
)

// 最近目录：后端持久化（0600 原子写，放 Thread 数据同目录），不经 localStorage。
// 读取按信任边界：形状不对（损坏/非 JSON/过大/非绝对路径）一律当空，不把坏文件变成错误。

const (
	recentFoldersMax  = 8
	recentFoldersFile = "recent-folders.json"
	recentFoldersCap  = 64 << 10
)

// recentFoldersFile 形状（v=1）。
type recentFoldersData struct {
	V       int      `json:"v"`
	Folders []string `json:"folders"`
}

func recentFoldersPath() string {
	return filepath.Join(filepath.Dir(domain.ThreadsDir()), recentFoldersFile)
}

// recentFoldersPathFn 落盘位置注入口：业务恒为 recentFoldersPath，单测可指到临时目录。
var recentFoldersPathFn = recentFoldersPath

// readRecentFolders 读最近目录，新的在前、去重、最多 8 条；形状不对返回空切片。
func readRecentFolders() []string {
	return readRecentFoldersAt(recentFoldersPathFn())
}

func readRecentFoldersAt(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, recentFoldersCap))
	if err != nil {
		return []string{}
	}
	var out recentFoldersData
	if err := json.Unmarshal(raw, &out); err != nil || out.V != 1 || len(out.Folders) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(out.Folders))
	folders := make([]string, 0, recentFoldersMax)
	for _, p := range out.Folders {
		if p == "" || !filepath.IsAbs(p) {
			return []string{} // 形状不对：整份当空，不半信半疑
		}
		p = filepath.Clean(p)
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		folders = append(folders, p)
		if len(folders) >= recentFoldersMax {
			break
		}
	}
	return folders
}

// writeRecentFoldersAt 0600 原子落盘（dirMode 0700）；写失败静默，不遮蔽建 Branch 的成功。
func writeRecentFoldersAt(path string, folders []string) error {
	data, err := json.MarshalIndent(recentFoldersData{V: 1, Folders: folders}, "", "  ")
	if err != nil {
		return err
	}
	return filewrite.WriteAtomic(path, append(data, '\n'), 0o700)
}

// recordRecentFolder 把新建 Branch 绑定的目录置顶记入最近目录（去重、最多 8 条）。
func recordRecentFolder(p string) {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return
	}
	p = filepath.Clean(p)
	folders := []string{p}
	for _, old := range readRecentFolders() {
		if old != p && len(folders) < recentFoldersMax {
			folders = append(folders, old)
		}
	}
	_ = writeRecentFoldersAt(recentFoldersPathFn(), folders)
}

// fsRecent GET /api/fs/recent -> {folders:[...]}（新的在前，最多 8 条）。
func (s *Server) fsRecent(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"folders": readRecentFolders()})
}

// recordRecentForBranch 供 createBranch 成功后调用：只记解析后的真实目录，临时 Branch 不记。
func recordRecentForBranch(raw string) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return
	}
	resolved, _, err := resolveExistingDir(p, fsHome())
	if err != nil {
		return
	}
	recordRecentFolder(resolved)
}
