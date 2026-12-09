package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// TestFSRoots roots 字段存在（home/cwd 键）。
func TestFSRoots(t *testing.T) {
	srv, _, _ := newTestServer()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fs/roots", nil))
	if rec.Code != 200 {
		t.Fatalf("roots 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"home", "cwd"} {
		v, ok := got[k]
		if !ok {
			t.Fatalf("roots 缺字段 %s: %s", k, rec.Body.String())
		}
		if _, ok := v.(string); !ok {
			t.Fatalf("roots 字段 %s 应为字符串: %s", k, rec.Body.String())
		}
	}
}

// TestFSList 两层目录：排序/dirs-only/hasChildren/截断标记 + 相对 400 + 不存在 404。
func TestFSList(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		u := "/api/fs/list?path=" + url.QueryEscape(path)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		return rec
	}

	root := t.TempDir()
	// 无序建目录 + 一个文件 + 一个空目录 + 一个带子目录的目录 + 隐藏目录。
	for _, d := range []string{"zeta", "alpha", "mid", filepath.Join("mid", "child"), "empty", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := get(root)
	if rec.Code != 200 {
		t.Fatalf("list 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Path string `json:"path"`
		Dirs []struct {
			Name        string `json:"name"`
			HasChildren bool   `json:"hasChildren"`
		} `json:"dirs"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != root {
		t.Fatalf("回包 path 应原样返回，实际 %q 期望 %q", got.Path, root)
	}
	// dirs-only：file.txt 不得出现；隐藏目录（.开头）不下发。
	for _, d := range got.Dirs {
		if d.Name == "file.txt" {
			t.Fatalf("只应列子目录，混入了文件: %s", rec.Body.String())
		}
		if len(d.Name) > 0 && d.Name[0] == '.' {
			t.Fatalf("隐藏目录不应下发: %s", rec.Body.String())
		}
	}
	// 排序：alpha < empty < mid < zeta。
	want := []string{"alpha", "empty", "mid", "zeta"}
	if len(got.Dirs) != len(want) {
		t.Fatalf("目录数不对，实际 %v 期望 %v (体=%s)", names(got.Dirs), want, rec.Body.String())
	}
	for i, w := range want {
		if got.Dirs[i].Name != w {
			t.Fatalf("未按名称排序，实际 %v 期望 %v", names(got.Dirs), want)
		}
	}
	// hasChildren：mid 有子目录 true，empty/alpha 无 false。
	byName := map[string]bool{}
	for _, d := range got.Dirs {
		byName[d.Name] = d.HasChildren
	}
	if !byName["mid"] {
		t.Fatalf("mid 下有 child，hasChildren 应 true: %s", rec.Body.String())
	}
	if byName["empty"] || byName["alpha"] {
		t.Fatalf("空目录 hasChildren 应 false: %s", rec.Body.String())
	}
	// 未超限不得标 truncated。
	if got.Truncated {
		t.Fatalf("未超 500 项不应截断: %s", rec.Body.String())
	}

	// 截断：超 500 项只回 500 并标 truncated:true。
	big := t.TempDir()
	// 命名零填充保证排序稳定（d00000…）。
	for i := 0; i < maxFSDirs+5; i++ {
		p := filepath.Join(big, filepath.FromSlash(jsonName(i)))
		if err := os.Mkdir(p, 0o755); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	rec = get(big)
	if rec.Code != 200 {
		t.Fatalf("截断 list 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var bigGot struct {
		Dirs      []any `json:"dirs"`
		Truncated bool  `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bigGot); err != nil {
		t.Fatal(err)
	}
	if len(bigGot.Dirs) != maxFSDirs {
		t.Fatalf("截断后应为 %d 项，实际 %d", maxFSDirs, len(bigGot.Dirs))
	}
	if !bigGot.Truncated {
		t.Fatalf("超限应标 truncated:true: %s", rec.Body.String())
	}

	// 相对路径 400。
	rec = get("rel/path")
	if rec.Code != 400 {
		t.Fatalf("相对路径应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	assertErrBody(t, rec)
	// 缺 path 参数同样 400。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fs/list", nil))
	if rec.Code != 400 {
		t.Fatalf("缺 path 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 不存在 404。
	rec = get(filepath.Join(root, "no-such-dir"))
	if rec.Code != 404 {
		t.Fatalf("不存在应 404，实际 %d %s", rec.Code, rec.Body.String())
	}
	assertErrBody(t, rec)
}

func names(ds []struct {
	Name        string `json:"name"`
	HasChildren bool   `json:"hasChildren"`
}) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Name)
	}
	return out
}

// jsonName 生成零填充序号名，保证排序稳定（d0000…）。
func jsonName(i int) string {
	const digits = "0123456789"
	n := i
	s := ""
	for k := 0; k < 5; k++ {
		s = string(digits[n%10]) + s
		n /= 10
	}
	return "d" + s
}

func assertErrBody(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
		t.Fatalf("错误体应为 {error}: %s", rec.Body.String())
	}
}
