//go:build ignore

// gen-winsyso.go 生成 cmd/tree/icon_windows_amd64.syso（PE COFF .rsrc 资源节）。
// 纯 Go stdlib：从 scripts/brand-grid.mjs 读唯一网格与色表，构造 RT_ICON
// （16/32/48/256，BMP DIB 32bpp BGRA + AND mask）与 RT_GROUP_ICON，
// Windows 构建（GOOS=windows GOARCH=amd64）自动链入可执行文件。
//
// 运行：在仓库根执行 go run scripts/gen-winsyso.go
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	rtIcon       = 3
	rtGroupIcon  = 14
	langID       = 0x0409
	iconSizes    = "16,32,48,256"
	outputSyso   = "cmd/tree/icon_windows_amd64.syso"
	gridSource   = "scripts/brand-grid.mjs"
	imageRel32NB = 0x0003     // IMAGE_REL_AMD64_ADDR32NB
	symClassStat = 3          // IMAGE_SYM_CLASS_STATIC
	scnDataRead  = 0x40000040 // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ
)

type rgb struct{ r, g, b, a uint8 }

type iconSpec struct {
	rows     []string
	trunkTop int
	radius   int
	cropX    int
	cropY    int
	cropW    int
	cropH    int
	bg       string
	leafHi   string
	leafMid  string
	leafLo   string
	woodHi   string
	woodMid  string
}

func hexRGB(s string) rgb {
	if len(s) != 7 || s[0] != '#' {
		panic("bad hex color: " + s)
	}
	v, err := strconv.ParseUint(s[1:], 16, 24)
	if err != nil {
		panic(err)
	}
	return rgb{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
}

func extract(src, name, open, close string) string {
	at := strings.Index(src, name)
	if at < 0 {
		panic("brand-grid.mjs 缺少 " + name)
	}
	a := strings.Index(src[at:], open)
	if a < 0 {
		panic("brand-grid.mjs 缺少 " + name + " 起始符")
	}
	a += at + len(open)
	b := strings.Index(src[a:], close)
	if b < 0 {
		panic("brand-grid.mjs 缺少 " + name + " 结束符")
	}
	return src[a : a+b]
}

func parseGrid() iconSpec {
	data, err := os.ReadFile(gridSource)
	if err != nil {
		panic(err)
	}
	src := string(data)
	spec := iconSpec{}
	for _, m := range regexp.MustCompile(`"([.HMLW]{16})"`).FindAllStringSubmatch(extract(src, "OAK_BRAND", "[", "]"), -1) {
		spec.rows = append(spec.rows, m[1])
	}
	if len(spec.rows) != 16 {
		panic(fmt.Sprintf("oak-brand 行数 %d ≠ 16", len(spec.rows)))
	}
	m := regexp.MustCompile(`TRUNK_TOP\s*=\s*(\d+)`).FindStringSubmatch(src)
	if m == nil {
		panic("brand-grid.mjs 缺少 TRUNK_TOP")
	}
	spec.trunkTop, _ = strconv.Atoi(m[1])

	block := extract(src, "APP_ICON", "{", "}")
	nums := map[string]int{}
	for _, kv := range regexp.MustCompile(`(\w+)\s*:\s*(\d+)\s*,`).FindAllStringSubmatch(block, -1) {
		n, _ := strconv.Atoi(kv[2])
		nums[kv[1]] = n
	}
	spec.radius, spec.cropX, spec.cropY, spec.cropW, spec.cropH = nums["radius"], nums["cropX"], nums["cropY"], nums["cropW"], nums["cropH"]
	colors := make(map[string]string)
	for _, kv := range regexp.MustCompile(`(\w+)\s*:\s*"(#[0-9a-f]{6})"\s*,`).FindAllStringSubmatch(block, -1) {
		colors[kv[1]] = kv[2]
	}
	spec.bg, spec.leafHi, spec.leafMid, spec.leafLo, spec.woodHi, spec.woodMid =
		colors["bg"], colors["leafHi"], colors["leafMid"], colors["leafLo"], colors["woodHi"], colors["woodMid"]
	if spec.cropX+spec.cropW > 16 || spec.cropY+spec.cropH > 16 || spec.bg == "" {
		panic("APP_ICON 解析失败")
	}
	return spec
}

// appIcon 复刻 brand-grid.mjs 的 appIconRGBA()。
func (s iconSpec) appIcon() [16][16]rgb {
	var g [16][16]rgb
	cornerCut := func(x, y int) bool {
		dx, dy := x, 15-x
		if 15-x < dx {
			dx = 15 - x
		}
		if 15-y < dy {
			dy = 15 - y
		}
		return dx+dy < s.radius
	}
	bg := hexRGB(s.bg)
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			if !cornerCut(x, y) {
				g[y][x] = bg
			}
		}
	}
	crown := make(map[byte]string)
	crown['H'], crown['M'], crown['L'] = s.leafHi, s.leafMid, s.leafLo
	trunk := make(map[byte]string)
	trunk['H'], trunk['W'], trunk['L'] = s.woodHi, s.woodMid, s.woodMid
	for y := 0; y < s.cropH; y++ {
		sy := s.cropY + y
		band := crown
		if sy >= s.trunkTop {
			band = trunk
		}
		for x := 0; x < s.cropW; x++ {
			ch := s.rows[sy][s.cropX+x]
			fill, ok := band[ch]
			if !ok {
				continue
			}
			px, py := s.cropX+x, s.cropY+y
			if !cornerCut(px, py) {
				g[py][px] = hexRGB(fill)
			}
		}
	}
	return g
}

// dib 输出 32bpp BGRA + AND mask（自下而上；AND mask 的 1 表示透明）。
func dib(grid [16][16]rgb, size int) []byte {
	scale := size / 16
	if scale*16 != size {
		panic("非整数倍缩放")
	}
	xorSize := size * size * 4
	maskStride := ((size + 31) / 32) * 4
	maskSize := maskStride * size
	buf := make([]byte, 40+xorSize+maskSize)
	binary.LittleEndian.PutUint32(buf[0:4], 40) // biSize
	binary.LittleEndian.PutUint32(buf[4:8], uint32(size))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(size*2)) // XOR + AND
	binary.LittleEndian.PutUint16(buf[12:14], 1)             // biPlanes
	binary.LittleEndian.PutUint16(buf[14:16], 32)            // biBitCount
	binary.LittleEndian.PutUint32(buf[20:24], uint32(xorSize+maskSize))

	for y := 0; y < size; y++ {
		gy := (size - 1 - y) / scale // DIB 自下而上
		for x := 0; x < size; x++ {
			c := grid[gy][x/scale]
			dst := 40 + (y*size+x)*4
			buf[dst], buf[dst+1], buf[dst+2], buf[dst+3] = c.b, c.g, c.r, c.a
			if c.a < 128 {
				off := 40 + xorSize + (size-1-y)*maskStride + x/8
				buf[off] |= 1 << (7 - uint(x%8))
			}
		}
	}
	return buf
}

func groupIcon(dibs [][]byte, sizes []int) []byte {
	out := make([]byte, 6+14*len(dibs))
	binary.LittleEndian.PutUint16(out[2:4], 1) // ICON type
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(dibs)))
	for i, d := range dibs {
		p := 6 + i*14
		if sizes[i] < 256 {
			out[p], out[p+1] = byte(sizes[i]), byte(sizes[i])
		}
		binary.LittleEndian.PutUint16(out[p+4:p+6], 1)
		binary.LittleEndian.PutUint16(out[p+6:p+8], 32)
		binary.LittleEndian.PutUint32(out[p+8:p+12], uint32(len(d)))
		binary.LittleEndian.PutUint16(out[p+12:p+14], uint16(i+1))
	}
	return out
}

type dirEntry struct {
	id  uint32
	sub bool
	off uint32
}

type rsrc struct {
	data   []byte
	relocs []uint32 // 需要重定位为 .rsrc 段 VA 的 32 位字段偏移
}

func (r *rsrc) align4() {
	for len(r.data)%4 != 0 {
		r.data = append(r.data, 0)
	}
}

func (r *rsrc) add(b []byte) uint32 {
	r.align4()
	off := uint32(len(r.data))
	r.data = append(r.data, b...)
	return off
}

func (r *rsrc) addDataEntry(payload []byte) uint32 {
	off := r.add(payload)
	r.align4()
	e := make([]byte, 16)
	binary.LittleEndian.PutUint32(e[0:4], off) // OffsetToData（RVA，重定位写入段 VA + off）
	binary.LittleEndian.PutUint32(e[4:8], uint32(len(payload)))
	deOff := r.add(e)
	r.relocs = append(r.relocs, deOff)
	return deOff
}

func (r *rsrc) dir(entries []dirEntry) []byte {
	out := make([]byte, 16+8*len(entries))
	binary.LittleEndian.PutUint16(out[14:16], uint16(len(entries)))
	for i, e := range entries {
		p := 16 + i*8
		binary.LittleEndian.PutUint32(out[p:p+4], e.id)
		v := e.off
		if e.sub {
			v |= 0x80000000
		}
		binary.LittleEndian.PutUint32(out[p+4:p+8], v)
	}
	return out
}

func buildRsrc(dibs [][]byte, sizes []int, grp []byte) []byte {
	r := &rsrc{}
	// 根目录固定 16 + 2*8 字节，子目录偏移相对整个 .rsrc 段起始处
	r.data = make([]byte, 32)

	iconIDs := make([]dirEntry, len(dibs))
	for i, d := range dibs {
		deOff := r.addDataEntry(d)
		langOff := r.add(r.dir([]dirEntry{{id: langID, off: deOff}}))
		iconIDs[i] = dirEntry{id: uint32(i + 1), sub: true, off: langOff}
	}
	iconTypeOff := r.add(r.dir(iconIDs))

	grpDE := r.addDataEntry(grp)
	grpLang := r.add(r.dir([]dirEntry{{id: langID, off: grpDE}}))
	grpTypeOff := r.add(r.dir([]dirEntry{{id: 1, sub: true, off: grpLang}}))

	copy(r.data[:32], r.dir([]dirEntry{
		{id: rtIcon, sub: true, off: iconTypeOff},
		{id: rtGroupIcon, sub: true, off: grpTypeOff},
	}))

	// COFF 对象：文件头(20) + 节头(40) + 节数据 + 重定位表 + 符号表(18) + 字符串表(4)
	relocOff := 60 + len(r.data)
	symOff := relocOff + 10*len(r.relocs)
	out := make([]byte, symOff+18+4)
	binary.LittleEndian.PutUint16(out[0:2], 0x8664) // IMAGE_FILE_MACHINE_AMD64
	binary.LittleEndian.PutUint16(out[2:4], 1)      // NumberOfSections
	binary.LittleEndian.PutUint32(out[8:12], uint32(symOff))
	binary.LittleEndian.PutUint32(out[12:16], 1) // NumberOfSymbols

	sh := out[20:60]
	copy(sh[0:8], ".rsrc")
	binary.LittleEndian.PutUint32(sh[16:20], uint32(len(r.data))) // SizeOfRawData
	binary.LittleEndian.PutUint32(sh[20:24], 60)                  // PointerToRawData
	binary.LittleEndian.PutUint32(sh[24:28], uint32(relocOff))
	binary.LittleEndian.PutUint32(sh[32:36], uint32(len(r.relocs)))
	binary.LittleEndian.PutUint32(sh[36:40], scnDataRead)
	copy(out[60:60+len(r.data)], r.data)

	for i, off := range r.relocs {
		p := relocOff + i*10
		binary.LittleEndian.PutUint32(out[p:p+4], off)
		binary.LittleEndian.PutUint32(out[p+4:p+8], 0) // 指向 .rsrc 节符号（索引 0）
		binary.LittleEndian.PutUint16(out[p+8:p+10], imageRel32NB)
	}
	sym := out[symOff : symOff+18]
	copy(sym[0:8], ".rsrc")
	binary.LittleEndian.PutUint16(sym[12:14], 1) // SectionNumber=1
	binary.LittleEndian.PutUint16(sym[14:16], 0) // Type=0
	sym[16] = symClassStat                       // StorageClass=STATIC
	return out
}

func main() {
	spec := parseGrid()
	grid := spec.appIcon()
	sizes := []int{16, 32, 48, 256}
	var dibs [][]byte
	for _, sz := range sizes {
		dibs = append(dibs, dib(grid, sz))
	}
	grp := groupIcon(dibs, sizes)
	syso := buildRsrc(dibs, sizes, grp)
	if err := os.WriteFile(outputSyso, syso, 0644); err != nil {
		panic(err)
	}
	fmt.Printf("生成 %s（%d bytes，RT_ICON %s + RT_GROUP_ICON，%d 处 VA 重定位）\n",
		outputSyso, len(syso), iconSizes, len(sizes)+1)
}
