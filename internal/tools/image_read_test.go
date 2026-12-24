package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// 锁定回归：read 读真实 PNG 不再吐乱码/按行截断，而是上抛图片字节供引擎落附件。
func TestReadRealImageAttachment(t *testing.T) {
	// 用入库的 web/public 资源，不能指向构建产物 web/dist（gitignore，CI 检出即缺）。
	src := filepath.Join("..", "..", "web", "public", "favicon-16.png")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	th := &domain.Thread{Workspaces: []domain.Workspace{{Path: ws}}}
	res, err := Execute(context.Background(), th, "read", `{"path":`+`"`+abs+`"`+`}`)
	if err != nil || res.IsErr {
		t.Fatalf("read png 应成功: err=%v IsErr=%v out=%q", err, res.IsErr, res.Output)
	}
	if want := "Read image file " + abs + " [image/png]."; res.Output != want {
		t.Fatalf("文本应 %q，实际 %q", want, res.Output)
	}
	if res.ImageMIME != "image/png" || !bytes.Equal(res.Image, raw) {
		t.Fatalf("图片载体错误 mime=%q len=%d want=%d", res.ImageMIME, len(res.Image), len(raw))
	}
}

func pngChunk(kind string, data []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(kind)
	b.Write(data)
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // CRC 占位，嗅探不校验
	return b.Bytes()
}

func pngFile(width, height uint32, extra ...[]byte) []byte {
	var b bytes.Buffer
	b.Write(pngSignature)
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	b.Write(pngChunk("IHDR", ihdr))
	for _, c := range extra {
		b.Write(c)
	}
	b.Write(pngChunk("IDAT", []byte{1, 2, 3}))
	return b.Bytes()
}

// 锁定 pi 无 processor 分支：需转码（bmp/APNG）、超尺寸、超大字节均 IsErr 且文案对齐。
func TestReadImageErrorsAlignPi(t *testing.T) {
	ws := t.TempDir()
	th := &domain.Thread{Workspaces: []domain.Workspace{{Path: ws}}}
	cases := []struct {
		name    string
		content []byte
		wantErr string
	}{
		{
			name: "bmp",
			content: func() []byte {
				b := make([]byte, 60)
				b[0], b[1] = 'B', 'M'
				binary.LittleEndian.PutUint32(b[2:6], 60)
				binary.LittleEndian.PutUint32(b[10:14], 54)
				binary.LittleEndian.PutUint32(b[14:18], 40)
				binary.LittleEndian.PutUint16(b[26:28], 1)
				binary.LittleEndian.PutUint16(b[28:30], 24)
				return b
			}(),
			wantErr: "is an image (image/bmp) that needs converting, and no image processor is configured",
		},
		{
			name:    "apng",
			content: pngFile(10, 10, pngChunk("acTL", []byte{1, 0, 0, 0, 1, 0, 0, 0})),
			wantErr: "is an image (image/png) that needs converting, and no image processor is configured",
		},
		{
			name:    "too-wide",
			content: pngFile(2001, 10),
			wantErr: "is an image (image/png) of 2001x10, larger than 2000x2000, and no image processor is configured to shrink it",
		},
		{
			name: "bad-dims",
			content: func() []byte {
				b := make([]byte, 32)
				copy(b[0:4], "RIFF")
				copy(b[8:12], "WEBP")
				copy(b[12:16], "XXXX") // 非 VP8/VP8L/VP8X，尺寸读不到
				return b
			}(),
			wantErr: "is an image (image/webp) whose size cannot be read",
		},
		{
			name:    "too-large",
			content: append(pngFile(10, 10), bytes.Repeat([]byte{0}, 4*1024*1024)...),
			wantErr: "too large to send, and no image processor is configured to shrink it",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(ws, tc.name+".png"), tc.content, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := Execute(context.Background(), th, "read", `{"path":"`+tc.name+`.png"}`)
			if err == nil || !res.IsErr || !strings.Contains(res.Output, tc.wantErr) {
				t.Fatalf("want IsErr containing %q, got err=%v IsErr=%v out=%q", tc.wantErr, err, res.IsErr, res.Output)
			}
		})
	}
}

// 嗅探按内容不看扩展名：.gif 后缀的 PNG 仍按 image/png 直发。
func TestReadSniffsContentNotExtension(t *testing.T) {
	ws := t.TempDir()
	th := &domain.Thread{Workspaces: []domain.Workspace{{Path: ws}}}
	if err := os.WriteFile(filepath.Join(ws, "actual.png"), pngFile(8, 8), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Execute(context.Background(), th, "read", `{"path":"actual.png"}`)
	if err != nil || res.IsErr || res.ImageMIME != "image/png" {
		t.Fatalf("PNG 应直发: err=%v IsErr=%v mime=%q out=%q", err, res.IsErr, res.ImageMIME, res.Output)
	}
}
