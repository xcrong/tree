package tools

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
)

// pi 的图片上限与嗅探口径（packages/durable/src/tools/image-processor.ts、image.ts）：
// 无 image processor 时只 inline 直发白名单格式，超限/需转码均回 IsErr。
const (
	imageHeaderBytes    = 32
	imageMaxWidth       = 2000
	imageMaxHeight      = 2000
	imageMaxBase64Bytes = 4.5 * 1024 * 1024
)

var pngSignature = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

// inlineImageMIME 无需 processor、模型可直接消费的格式（pi INLINE_IMAGE_TYPES）。
func inlineImageMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func startsWithBytes(b, prefix []byte) bool {
	return len(b) >= len(prefix) && string(b[:len(prefix)]) == string(prefix)
}

func startsWithASCII(b []byte, offset int, s string) bool {
	if len(b) < offset+len(s) {
		return false
	}
	return string(b[offset:offset+len(s)]) == s
}

func uint16LE(b []byte, o int) int {
	if o+2 > len(b) {
		return 0
	}
	return int(b[o]) | int(b[o+1])<<8
}

func uint16BE(b []byte, o int) int {
	if o+2 > len(b) {
		return 0
	}
	return int(b[o])<<8 | int(b[o+1])
}

func uint32BE(b []byte, o int) int64 {
	if o+4 > len(b) {
		return 0
	}
	return int64(b[o])<<24 | int64(b[o+1])<<16 | int64(b[o+2])<<8 | int64(b[o+3])
}

func uint32LE(b []byte, o int) int64 {
	if o+4 > len(b) {
		return 0
	}
	return int64(b[o]) | int64(b[o+1])<<8 | int64(b[o+2])<<16 | int64(b[o+3])<<24
}

func isPng(b []byte) bool {
	return len(b) >= 16 && uint32BE(b, 8) == 13 && startsWithASCII(b, 12, "IHDR")
}

func isBmp(b []byte) bool {
	if len(b) < 26 {
		return false
	}
	declaredFileSize := uint32LE(b, 2)
	pixelDataOffset := uint32LE(b, 10)
	dibHeaderSize := uint32LE(b, 14)
	if declaredFileSize != 0 && declaredFileSize < 26 {
		return false
	}
	if pixelDataOffset < 14+dibHeaderSize {
		return false
	}
	if declaredFileSize != 0 && pixelDataOffset >= declaredFileSize {
		return false
	}
	var planes, bpp int
	switch {
	case dibHeaderSize == 12:
		planes, bpp = uint16LE(b, 22), uint16LE(b, 24)
	case dibHeaderSize >= 40 && dibHeaderSize <= 124:
		if len(b) < 30 {
			return false
		}
		planes, bpp = uint16LE(b, 26), uint16LE(b, 28)
	default:
		return false
	}
	if planes != 1 {
		return false
	}
	switch bpp {
	case 1, 4, 8, 16, 24, 32:
		return true
	default:
		return false
	}
}

// detectImageMIME 按文件头嗅探（不看扩展名）；PNG 需扫 chunk 排除 APNG。
func detectImageMIME(header []byte) string {
	if startsWithBytes(header, []byte{0xff, 0xd8, 0xff}) {
		if len(header) >= 4 && header[3] == 0xf7 {
			return ""
		}
		return "image/jpeg"
	}
	if startsWithBytes(header, pngSignature) {
		if isPng(header) && !isAnimatedPNG(header) {
			return "image/png"
		}
		return ""
	}
	if startsWithASCII(header, 0, "GIF87a") || startsWithASCII(header, 0, "GIF89a") {
		return "image/gif"
	}
	if startsWithASCII(header, 0, "RIFF") && startsWithASCII(header, 8, "WEBP") {
		return "image/webp"
	}
	if startsWithASCII(header, 0, "BM") && isBmp(header) {
		return "image/bmp"
	}
	return ""
}

func isAnimatedPNG(b []byte) bool {
	for offset := len(pngSignature); offset+8 <= len(b); {
		chunkLen := uint32BE(b, offset)
		if startsWithASCII(b, offset+4, "acTL") {
			return true
		}
		if startsWithASCII(b, offset+4, "IDAT") {
			return false
		}
		next := int64(offset) + 8 + chunkLen + 4
		if next <= int64(offset) || next > int64(len(b)) {
			return false
		}
		offset = int(next)
	}
	return false
}

// detectImageMIMEOf 对文件做头嗅探：只读 32 字节，PNG 再按块头扫到 acTL/IDAT。
// APNG 识别为 image/png 且 needsConvert=true（无 processor 时回 needs converting 错误）。
func detectImageMIMEOf(f *os.File, size int64) (mime string, needsConvert bool, err error) {
	readLen := min(size, int64(imageHeaderBytes))
	header := make([]byte, readLen)
	if readLen > 0 {
		if _, err := io.ReadFull(f, header); err != nil {
			return "", false, err
		}
	}
	if !startsWithBytes(header, pngSignature) {
		return detectImageMIME(header), false, nil
	}
	if !isPng(header) {
		return "", false, nil
	}
	// io.ReadFull 可能把文件指针推过 32 字节；块扫描用 ReadAt 不受当前偏移影响。
	buf := make([]byte, 8)
	for offset := int64(len(pngSignature)); offset+8 <= size; {
		if _, err := f.ReadAt(buf, offset); err != nil {
			return "image/png", true, nil
		}
		chunkLen := uint32BE(buf, 0)
		if startsWithASCII(buf, 4, "acTL") {
			return "image/png", true, nil
		}
		if startsWithASCII(buf, 4, "IDAT") {
			return "image/png", false, nil
		}
		next := offset + 8 + chunkLen + 4
		if next <= offset || next > size {
			return "image/png", true, nil
		}
		offset = next
	}
	return "image/png", true, nil
}

// imageDimensions 只读文件头声明的宽高，不整图 decode（pi imageDimensions）。
func imageDimensions(b []byte, mime string) (int, int, bool) {
	switch mime {
	case "image/png":
		if len(b) < 24 {
			return 0, 0, false
		}
		return int(uint32BE(b, 16)), int(uint32BE(b, 20)), true
	case "image/gif":
		if len(b) < 10 {
			return 0, 0, false
		}
		return uint16LE(b, 6), uint16LE(b, 8), true
	case "image/webp":
		if len(b) < 30 {
			return 0, 0, false
		}
		switch {
		case startsWithASCII(b, 12, "VP8 "):
			return uint16LE(b, 26) & 0x3fff, uint16LE(b, 28) & 0x3fff, true
		case startsWithASCII(b, 12, "VP8L"):
			bits := uint32LE(b, 21)
			return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, true
		case startsWithASCII(b, 12, "VP8X"):
			uint24 := func(o int) int { return uint16LE(b, o) + (int(b[o+2]) << 16) }
			return uint24(24) + 1, uint24(27) + 1, true
		default:
			return 0, 0, false
		}
	case "image/jpeg":
		for offset := 2; offset+9 <= len(b); {
			if b[offset] != 0xff {
				return 0, 0, false
			}
			marker := b[offset+1]
			if marker == 0xff {
				offset++
				continue
			}
			if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
				return uint16BE(b, offset+7), uint16BE(b, offset+5), true
			}
			segLen := uint16BE(b, offset+2)
			if segLen < 2 {
				return 0, 0, false
			}
			offset += 2 + segLen
		}
		return 0, 0, false
	default:
		return 0, 0, false
	}
}

func imageResultError(msg string) (Result, error) {
	return Result{Output: msg, IsErr: true}, errors.New(msg)
}

// runReadImage 对齐 pi 的「无 image processor」分支：inline 白名单且尺寸/字节在上限内直接上抛，
// 需转码（bmp/APNG）或超限一律 IsErr 回 pi 文案。
func runReadImage(f *os.File, size int64, path, mime string) (Result, error) {
	if !inlineImageMIME(mime) {
		return imageResultError(fmt.Sprintf("%s is an image (%s) that needs converting, and no image processor is configured", path, mime))
	}
	const shrinkNote = "and no image processor is configured to shrink it"
	if base64.StdEncoding.EncodedLen(int(size)) > imageMaxBase64Bytes {
		return imageResultError(fmt.Sprintf("%s is an image (%s) of %s, too large to send, %s", path, mime, formatSize(int(size)), shrinkNote))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Result{IsErr: true}, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return Result{IsErr: true}, err
	}
	w, h, ok := imageDimensions(data, mime)
	if !ok {
		return imageResultError(fmt.Sprintf("%s is an image (%s) whose size cannot be read", path, mime))
	}
	if w > imageMaxWidth || h > imageMaxHeight {
		return imageResultError(fmt.Sprintf("%s is an image (%s) of %dx%d, larger than %dx%d, %s", path, mime, w, h, imageMaxWidth, imageMaxHeight, shrinkNote))
	}
	return Result{Output: fmt.Sprintf("Read image file %s [%s].", path, mime), Image: data, ImageMIME: mime}, nil
}
