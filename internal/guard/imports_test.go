package guard

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// AGENTS §2 铁律：internal/engine|domain|tools|providers|transport 永不 import UI，
// 前后端只经 transport/http 通信。机械门禁把当前合法的层向锁死，防回归：
//   - 改回 engine 直接 import transport（事件类型真源已下沉 internal/events）；
//   - 内层包反向 import 外层包（如 updater → transport，更新 DTO 真源在 internal/apicontract）；
//   - internal/* import cmd 或根包（webdist 内嵌 dist = UI）与 systray/Wails（本地 UI）。
//
// 覆盖范围：递归遍历 internal 下全部包目录（含嵌套子包，跳过 testdata 与 *_test.go），
// 且每个包目录都必须在下面的分层表登记——表外新包直接红灯，不再有漏网盲区。
const modulePath = "github.com/xcrong/tree"

// guardLayers 是 internal 包的分层表：键是包目录相对 internal/ 的路径（嵌套子包写
// "父包/子包"），值是层号（越小越底层）。规则是「只能依赖严格更低的层」：同层或上层
// 一律禁止，层号本身就能堵住反向依赖，不必为每对包手写规则。
//
// 为什么要求登记：旧版只硬编码 engine/domain/tools/providers/providerctl/transport
// 几组禁令，新包（如 updater）或嵌套子包天然不在规则里；登记制让漏网直接变测试失败。
var guardLayers = map[string]int{
	// L0 基座：无 internal 依赖（apicontract 是 HTTP 边界 DTO/错误真源）。
	"apicontract": 0,
	"version":     0,
	"textutil":    0,
	"filewrite":   0,
	"guard":       0, // 本包只做静态扫描，无生产 import
	// L1 基础设施：只能依赖 L0。
	"logging": 1, // -> textutil
	"domain":  1, // -> filewrite, textutil
	// L2 能力层。
	"events":    2, // -> domain
	"tools":     2, // -> domain, version
	"providers": 2, // -> apicontract, domain, filewrite, logging, version
	// L3 组合层。
	"prompt":      3, // -> domain, textutil, tools
	"mcp":         3, // -> filewrite, logging, tools, version
	"providerctl": 3, // -> apicontract, domain, logging, providers
	// L4 编排层：engine 与 updater 并列，互不依赖。
	"engine":  4, // -> apicontract, domain, events, filewrite, logging, prompt, providers, textutil, tools
	"updater": 4, // -> apicontract, version
	// L5 HTTP 边界。
	"transport": 5, // -> apicontract, domain, events, logging, mcp, prompt, textutil, version
	// L6 装配层。
	"serve": 6, // -> 以上全部 + transport
}

// extraForbidden 是层号之外的显式禁令：更新核心只做清单/校验/替换/重启，
// 不该依赖承载业务状态、会话或 HTTP 边界的包（即使对方层号更低也不行）。
var extraForbidden = map[string][]string{
	"updater": {"engine", "domain", "tools", "providers", "providerctl", "mcp", "transport"},
}

// importRule 是一个包的禁令集合。prefixes 按路径段边界匹配：命中该包及其嵌套子包，
// 不误伤同前缀的别的包名（"…/internal/tools" 不会命中 "…/internal/toolshed"）。
type importRule struct {
	prefixes []string
	exact    []string
}

func (r importRule) hit(imp string) bool {
	for _, x := range r.exact {
		if imp == x {
			return true
		}
	}
	for _, p := range r.prefixes {
		if imp == p || strings.HasPrefix(imp, p+"/") {
			return true
		}
	}
	return false
}

// ruleFor 返回该包目录的禁令；ok=false 表示未在分层表登记（门禁据此判失败）。
func ruleFor(pkg string) (importRule, bool) {
	rank, ok := guardLayers[pkg]
	if !ok {
		return importRule{}, false
	}
	// 每个 internal 包都不许 import UI：根包（webdist 内嵌 dist）、cmd、systray、Wails。
	r := importRule{
		exact:    []string{modulePath},
		prefixes: []string{modulePath + "/cmd", "github.com/gogpu/systray", "github.com/wailsapp"},
	}
	// 分层序：同层与上层一律禁止（自身跳过，自引用由编译器判错）。
	for p, pr := range guardLayers {
		if p == pkg || pr < rank {
			continue
		}
		r.prefixes = append(r.prefixes, modulePath+"/internal/"+p)
	}
	for _, p := range extraForbidden[pkg] {
		r.prefixes = append(r.prefixes, modulePath+"/internal/"+p)
	}
	sort.Strings(r.prefixes)
	return r, true
}

type importViolation struct {
	file   string
	imp    string
	pkg    string
	reason string
}

// collectPkgDirs 递归收集 internal 下的包目录（相对 internal 的路径，嵌套包形如
// "updater/sub"）：只收含任意 .go 文件的目录，testdata 整棵跳过（它不是包，
// internal/providers/testdata 就是这么一份夹具目录）。
func collectPkgDirs(internalDir string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == "testdata" {
			return fs.SkipDir
		}
		rel, rerr := filepath.Rel(internalDir, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		has, herr := dirHasGo(path)
		if herr != nil {
			return herr
		}
		if has {
			dirs = append(dirs, filepath.ToSlash(rel))
		}
		return nil
	})
	return dirs, err
}

// dirHasGo 判断目录是否含 .go 文件（含 _test.go：只放测试的目录也是包目录，同样要登记）。
func dirHasGo(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			return true, nil
		}
	}
	return false, nil
}

// prodGoFiles 列出目录里的生产 .go 文件（排除 *_test.go：门禁只看生产 import 图）。
func prodGoFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	return out, nil
}

// checkTree 是门禁核心（root 可注入，便于单测造合成树而不写死真实仓路径）：
// 扫 root/internal 下每个包目录的生产 .go import，返回违规明细与已扫包目录数。
func checkTree(root string) (violations []importViolation, scanned int, err error) {
	internalDir := filepath.Join(root, "internal")
	dirs, err := collectPkgDirs(internalDir)
	if err != nil {
		return nil, 0, err
	}
	for _, pkg := range dirs {
		scanned++
		dir := filepath.Join(internalDir, filepath.FromSlash(pkg))
		rule, ok := ruleFor(pkg)
		if !ok {
			rel, _ := filepath.Rel(root, dir)
			violations = append(violations, importViolation{
				file: filepath.ToSlash(rel), pkg: pkg,
				reason: "未在 guard 分层表登记：新包必须先在 internal/guard/imports_test.go 的 guardLayers 登记层号（规则缺位即红灯）",
			})
			continue
		}
		files, ferr := prodGoFiles(dir)
		if ferr != nil {
			return nil, 0, ferr
		}
		for _, f := range files {
			rel, _ := filepath.Rel(root, f)
			fset := token.NewFileSet()
			af, perr := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
			if perr != nil {
				return nil, 0, fmt.Errorf("解析 %s 失败: %w", f, perr)
			}
			for _, spec := range af.Imports {
				imp := strings.Trim(spec.Path.Value, "\x22")
				if !rule.hit(imp) {
					continue
				}
				violations = append(violations, importViolation{
					file: filepath.ToSlash(rel), imp: imp, pkg: pkg,
					reason: "越层 import（AGENTS §2：前后端只经 transport/http 通信，内层不得反向依赖外层/UI）",
				})
			}
		}
	}
	return violations, scanned, nil
}

// formatViolations 生成主测试的报错文案，保持既有格式：头行 + 逐条「文件 -> 包（原因）」。
func formatViolations(vs []importViolation) string {
	sort.Slice(vs, func(i, j int) bool { return vs[i].file+vs[i].imp < vs[j].file+vs[j].imp })
	var sb strings.Builder
	sb.WriteString("分层 import 门禁未通过：\n")
	for _, v := range vs {
		sb.WriteString("  " + v.file)
		if v.imp != "" {
			sb.WriteString(" -> " + v.imp)
		}
		sb.WriteString("（" + v.reason + "）\n")
	}
	return sb.String()
}

func TestImportBoundaries(t *testing.T) {
	bad, scanned, err := checkTree(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("扫描 internal 包目录失败: %v", err)
	}
	if scanned == 0 {
		t.Fatal("未扫到任何 internal 包目录：扫描器失效，门禁形同虚设")
	}
	if len(bad) == 0 {
		return
	}
	t.Fatal(formatViolations(bad))
}

// 锁 1：updater 必须保持「低层核心」定位——不得反向 import transport（更新回包与
// ErrNoBackup 真源已下沉 internal/apicontract），也不得够到业务/会话层。
// 防将来有人删掉 extraForbidden 里的这条或把 updater 挪到 transport 之上。
func TestUpdaterStaysBelowTransport(t *testing.T) {
	rule, ok := ruleFor("updater")
	if !ok {
		t.Fatal("updater 未在 guard 分层表登记")
	}
	for _, p := range []string{"transport", "engine", "domain", "tools", "providers", "providerctl", "mcp", "serve"} {
		if !rule.hit(modulePath + "/internal/" + p) {
			t.Errorf("updater 的禁令缺 %s（updater 只依赖 apicontract/version）", p)
		}
	}
	// 合法依赖不得被误禁，否则规则会把真实 import 图判红、逼人把规则删掉。
	for _, p := range []string{"apicontract", "version"} {
		if rule.hit(modulePath + "/internal/" + p) {
			t.Errorf("updater 的禁令误伤合法依赖 %s", p)
		}
	}
}

// 锁 2：低层共享包必须保持零反向依赖；且任何层都继续禁 UI（根包/cmd/systray/Wails）。
func TestLowLayerPackagesStayLeafAndBanUI(t *testing.T) {
	for _, low := range []string{"apicontract", "version", "filewrite", "textutil"} {
		rule, ok := ruleFor(low)
		if !ok {
			t.Fatalf("%s 未在 guard 分层表登记", low)
		}
		for _, p := range []string{"engine", "providers", "transport", "tools", "updater", "mcp", "domain", "serve"} {
			if !rule.hit(modulePath + "/internal/" + p) {
				t.Errorf("%s 的禁令缺 %s（低层共享包只能依赖更低层或零依赖）", low, p)
			}
		}
	}
	rule, ok := ruleFor("serve")
	if !ok {
		t.Fatal("serve 未在 guard 分层表登记")
	}
	for _, ui := range []string{modulePath, modulePath + "/cmd/tree", "github.com/gogpu/systray", "github.com/wailsapp/wails/v3"} {
		if !rule.hit(ui) {
			t.Errorf("serve 的禁令缺 UI 包 %s", ui)
		}
	}
}

// 锁 3：元约束 + 递归扫描。用 t.TempDir 造合成树，验证三件：
// 表外新包被检出、嵌套子包（父包已登记而子包未登记）也被检出、testdata 与 *_test.go 不误报。
func TestCheckTreeFlagsUnregisteredAndNestedPackages(t *testing.T) {
	root := t.TempDir()
	// 表内包（apicontract, L0）反向 import 上层 domain → 越层违规。
	writeTreeFile(t, filepath.Join(root, "internal", "apicontract", "a.go"),
		"package apicontract\n\nimport _ \"github.com/xcrong/tree/internal/domain\"\n")
	// 表外新包 → 未登记违规（旧门禁对这类包毫无规则）。
	writeTreeFile(t, filepath.Join(root, "internal", "newpkg", "n.go"),
		"package newpkg\n\nimport _ \"github.com/xcrong/tree/internal/version\"\n")
	// 嵌套子包：父包 updater 已登记，子包 updater/deep 未登记 → 未登记违规（旧门禁不递归，看不见）。
	writeTreeFile(t, filepath.Join(root, "internal", "updater", "deep", "d.go"),
		"package deep\n\nimport _ \"github.com/xcrong/tree/internal/transport\"\n")
	// testdata 不是包：不要求登记、也不报违规。
	writeTreeFile(t, filepath.Join(root, "internal", "providers", "testdata", "t.go"),
		"package testdata\n\nimport _ \"github.com/xcrong/tree/internal/transport\"\n")
	// 只有 _test.go 的目录仍算包目录（要登记），但测试文件的 import 不进生产图。
	writeTreeFile(t, filepath.Join(root, "internal", "version", "v_test.go"),
		"package version\n\nimport _ \"github.com/xcrong/tree/internal/transport\"\n")

	bad, scanned, err := checkTree(root)
	if err != nil {
		t.Fatalf("扫描合成树失败: %v", err)
	}
	// 包目录 = apicontract、newpkg、updater/deep、version（testdata 跳过）。
	if scanned != 4 {
		t.Fatalf("包目录数 = %d，期望 4（apicontract/newpkg/updater/deep/version）", scanned)
	}
	got := make(map[string]bool, len(bad))
	for _, v := range bad {
		got[v.file+"|"+v.imp] = true
	}
	want := []string{
		"internal/apicontract/a.go|" + modulePath + "/internal/domain",
		"internal/newpkg|",
		"internal/updater/deep|",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("应被检出但漏了: %s\n实际违规:\n%s", w, formatViolations(bad))
		}
	}
	if len(bad) != len(want) {
		t.Errorf("违规条数 = %d，期望 %d（只有上述三条）：\n%s", len(bad), len(want), formatViolations(bad))
	}
}

// writeTreeFile 造合成门禁树用（只写文件，不建仓）。
func writeTreeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录 %s 失败: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败: %v", path, err)
	}
}
