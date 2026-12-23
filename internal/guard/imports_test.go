package guard

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// AGENTS §2 铁律：internal/engine|domain|tools|providers|transport 永不 import UI，
// 前后端只经 transport/http 通信。机械门禁把当前合法的层向锁死，防回归：
//   - 改回 engine 直接 import transport（事件类型真源已下沉 internal/events）；
//   - 内层包反向 import 外层包（transport/engine/providers）；
//   - internal/* import cmd 或根包（webdist 内嵌 dist = UI）与 systray（本地 UI）。
const modulePath = "github.com/xcrong/tree"

// forbiddenFor 返回该 internal 包禁止 import 的路径前缀（prefix 匹配，精确禁根包）。
func forbiddenFor(pkg string) (prefixes []string, exact []string) {
	exact = append(exact, modulePath, "github.com/gogpu/systray")
	prefixes = append(prefixes, modulePath+"/cmd/")
	switch pkg {
	case "engine", "domain", "tools", "providers", "providerctl":
		prefixes = append(prefixes, modulePath+"/internal/transport")
	}
	switch pkg {
	case "domain", "tools", "providers", "transport":
		prefixes = append(prefixes, modulePath+"/internal/engine")
	}
	if pkg == "transport" {
		prefixes = append(prefixes, modulePath+"/internal/providers")
	}
	return prefixes, exact
}

type importViolation struct {
	file   string
	imp    string
	pkg    string
	reason string
}

func TestImportBoundaries(t *testing.T) {
	root := filepath.Join("..", "..")
	internalDir := filepath.Join(root, "internal")
	entries, err := os.ReadDir(internalDir)
	if err != nil {
		t.Fatalf("读 internal 目录失败: %v", err)
	}
	var bad []importViolation
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pkg := e.Name()
		prefixes, exact := forbiddenFor(pkg)
		dir := filepath.Join(internalDir, pkg)
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatalf("列文件失败 %s: %v", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue // 只看生产 import 图
			}
			fset := token.NewFileSet()
			af, perr := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
			if perr != nil {
				t.Fatalf("解析 %s 失败: %v", f, perr)
			}
			rel, _ := filepath.Rel(root, f)
			for _, spec := range af.Imports {
				imp := strings.Trim(spec.Path.Value, "\x22")
				hit := false
				for _, x := range exact {
					if imp == x {
						hit = true
					}
				}
				for _, p := range prefixes {
					if strings.HasPrefix(imp, p) {
						hit = true
					}
				}
				if hit {
					bad = append(bad, importViolation{file: rel, imp: imp, pkg: pkg, reason: "越层 import（AGENTS §2：前后端只经 transport/http 通信，内层不得反向依赖外层/UI）"})
				}
			}
		}
	}
	if len(bad) == 0 {
		return
	}
	sort.Slice(bad, func(i, j int) bool { return bad[i].file+bad[i].imp < bad[j].file+bad[j].imp })
	var sb strings.Builder
	sb.WriteString("分层 import 门禁未通过：\n")
	for _, v := range bad {
		sb.WriteString("  " + v.file + " -> " + v.imp + "（" + v.reason + "）\n")
	}
	t.Fatal(sb.String())
}
