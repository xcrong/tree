package transport

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/session"
)

// TestPromptBlocksTransport 带图 prompt 进 Messages：上传附件→prompt(blocks)→
// user 消息 text+image（Name=附件 ID Args=mime 透传）；空 text+有图允许，
// 双空 400，非法附件 400（含附件/图片），缺 blocks 400（含 blocks）。
func TestPromptBlocksTransport(t *testing.T) {
	srv, fake, _ := newTestServer()
	fake.mu.Lock()
	fake.storeDir = t.TempDir()
	fake.mu.Unlock()

	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)

	rec = postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"t","workspaces":[]}`)
	if rec.Code != 201 {
		t.Fatalf("建 Thread 码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	thID, _ := created["id"].(string)

	raw := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	attID, err := session.SaveAttachment(fake.StoreDir(), thID, "a.png", "image/png", raw)
	if err != nil {
		t.Fatalf("预存附件失败: %v", err)
	}

	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"看这张图"},{"kind":"image","imageId":"`+attID+`"}]}`)
	if rec.Code != 200 {
		t.Fatalf("带图 prompt 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var pr map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil || pr["taskId"] == "" {
		t.Fatalf("prompt 回包不对: %s err=%v", rec.Body.String(), err)
	}

	fake.mu.Lock()
	stored := *fake.threads[thID]
	fake.mu.Unlock()
	if len(stored.Messages) == 0 {
		t.Fatal("带图 prompt 后应有 user 消息")
	}
	um := stored.Messages[len(stored.Messages)-1]
	if len(um.Blocks) != 2 {
		t.Fatalf("user 消息应为 text+image 两块，实际 %+v", um.Blocks)
	}
	if um.Blocks[0].Kind != "text" || um.Blocks[0].Text != "看这张图" {
		t.Fatalf("首块应为 text 原文，实际 %+v", um.Blocks[0])
	}
	if um.Blocks[1].Kind != "image" || um.Blocks[1].Name != attID || um.Blocks[1].Args != "image/png" {
		t.Fatalf("图块应为 {image, Name=attID, Args=mime}，实际 %+v", um.Blocks[1])
	}

	// 下发透传：image 块 Name=attID Args=mime 原样到前端（零改口径）。
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/threads/"+thID, nil))
	if rec.Code != 200 {
		t.Fatalf("单会话码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var single threadDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range single.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "image" && b.Name == attID && b.Args == "image/png" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("下发应透传 image 块 {Name=attID, Args=mime}: %s", rec.Body.String())
	}

	// 空 text+有图允许（纯图 prompt）。
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"image","imageId":"`+attID+`"}]}`)
	if rec.Code != 200 {
		t.Fatalf("空 text+有图应 200，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 双空 400（含空/附件）。
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[]}`)
	if rec.Code != 400 {
		t.Fatalf("双空应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{}`)
	if rec.Code != 400 {
		t.Fatalf("缺 blocks 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "blocks") {
		t.Fatalf("缺 blocks 错应含 blocks：%s", body)
	}

	// 非法附件 400（含附件/图片）。
	rec = postJSON(t, srv, "/api/threads/"+thID+"/prompt", `{"blocks":[{"kind":"text","text":"坏图"},{"kind":"image","imageId":"evil.png"}]}`)
	if rec.Code != 400 {
		t.Fatalf("非法 attID 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "附件") && !strings.Contains(body, "图片") {
		t.Fatalf("非法图错应含附件/图片：%s", body)
	}
}

// TestUploadGetAttachment 上传下载全链：multipart 上传→201{attId,mime,size,url}→
// 二进制回读；跨 thread 读 404（越权拒绝）；非法 ID 400；坏 mime/超限/空字段 400。
func TestUploadGetAttachment(t *testing.T) {
	srv, fake, _ := newTestServer()
	fake.mu.Lock()
	fake.storeDir = t.TempDir()
	fake.mu.Unlock()
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/branches", `{"title":"p"}`)
	if rec.Code != 201 {
		t.Fatalf("建项目码=%d 体=%s", rec.Code, rec.Body.String())
	}
	var proj map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	brID, _ := proj["id"].(string)
	mkThread := func(title string) string {
		r := postJSON(t, srv, "/api/branches/"+brID+"/threads", `{"title":"`+title+`","workspaces":[]}`)
		if r.Code != 201 {
			t.Fatalf("建 Thread 码=%d 体=%s", r.Code, r.Body.String())
		}
		var c map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		id, _ := c["id"].(string)
		if id == "" {
			t.Fatalf("建 Thread 无 id: %s", r.Body.String())
		}
		return id
	}
	th1 := mkThread("t1")
	th2 := mkThread("t2")

	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 9, 9, 9}
	upload := func(threadID, field, filename, ctype string, data []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+filename+`"`)
		hdr.Set("Content-Type", ctype)
		pw, err := mw.CreatePart(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/threads/"+threadID+"/attachments", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec = upload(th1, "image", "a.png", "image/png", png)
	if rec.Code != 201 {
		t.Fatalf("上传应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var up map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	attID, _ := up["attId"].(string)
	if attID == "" || !strings.HasPrefix(attID, "att_") {
		t.Fatalf("上传回包 attId 不对: %s", rec.Body.String())
	}
	if up["mime"] != "image/png" {
		t.Fatalf("上传回包 mime 不对: %s", rec.Body.String())
	}
	if sz, _ := up["size"].(float64); int(sz) != len(png) {
		t.Fatalf("上传回包 size 不对: %s", rec.Body.String())
	}
	url, _ := up["url"].(string)
	if url != "/api/threads/"+th1+"/attachments/"+attID {
		t.Fatalf("上传回包 url 不对: %s", rec.Body.String())
	}

	// 二进制回读：Content-Type 按 mime，内容一致。
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, url, nil))
	if get.Code != 200 {
		t.Fatalf("下载应 200，实际 %d %s", get.Code, get.Body.String())
	}
	if ct := get.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("下载 Content-Type 应 image/png，实际 %q", ct)
	}
	if body, _ := io.ReadAll(get.Result().Body); !bytes.Equal(body, png) {
		t.Fatal("下载内容与上传不一致")
	}

	// 越权拒绝：跨 thread 读同 attID →404。
	get = httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/threads/"+th2+"/attachments/"+attID, nil))
	if get.Code != http.StatusNotFound {
		t.Fatalf("跨 thread 读应 404，实际 %d %s", get.Code, get.Body.String())
	}

	// 非法 ID →400（防 ../ 逃逸经 session 校验）。
	get = httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/threads/"+th1+"/attachments/evil.png", nil))
	if get.Code != http.StatusBadRequest {
		t.Fatalf("非法 attID 应 400，实际 %d %s", get.Code, get.Body.String())
	}

	// file 字段兼容。
	rec = upload(th1, "file", "b.jpg", "image/jpeg", []byte{0xFF, 0xD8, 0xFF, 1, 2, 3})
	if rec.Code != 201 {
		t.Fatalf("file 字段应兼容 201，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 坏 mime →400。
	rec = upload(th1, "image", "c.gif", "image/gif", []byte("GIF89a"))
	if rec.Code != 400 {
		t.Fatalf("坏 mime 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 超 5MB →400。
	big := make([]byte, session.MaxAttachmentBytes+1)
	rec = upload(th1, "image", "big.png", "image/png", big)
	if rec.Code != 400 {
		t.Fatalf("超限应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 缺字段 →400。
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/threads/"+th1+"/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("缺字段应 400，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 未知 thread 上传/下载 →404。
	rec = upload("th_404", "image", "a.png", "image/png", png)
	if rec.Code != 404 {
		t.Fatalf("未知 thread 上传应 404，实际 %d %s", rec.Code, rec.Body.String())
	}
	get = httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/threads/th_404/attachments/"+attID, nil))
	if get.Code != http.StatusNotFound {
		t.Fatalf("未知 thread 下载应 404，实际 %d %s", get.Code, get.Body.String())
	}
}
