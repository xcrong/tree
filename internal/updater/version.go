package updater

import (
	"strconv"
	"strings"
)

// CompareVersion 按语义化版本比较远端与当前版本（1/0/-1），供外部形态复用同一口径；
// 内部调用 compareVersion，避免两套比较标准分叉。
func CompareVersion(a, b string) int { return compareVersion(a, b) }

// compareVersion 按语义化版本比较：核心数值段（含第四段）等长补零，非法段回 0；
// 核心相等时正式版 > 预发布版，预发布按点分标识符比较（数字数值比、数字 < 字母）。
// 返回 1(a>b)/0(相等)/-1(a<b)。
func compareVersion(a, b string) int {
	ca, pa := parseVersion(a)
	cb, pb := parseVersion(b)
	n := len(ca)
	if len(cb) > n {
		n = len(cb)
	}
	if n < 3 {
		n = 3
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(ca) {
			x = ca[i]
		}
		if i < len(cb) {
			y = cb[i]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return comparePrerelease(pa, pb)
}

// parseVersion 拆出核心数值段与预发布标识符；构建元数据（+...）忽略。
func parseVersion(v string) ([]int, []string) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	var pre []string
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = strings.Split(v[i+1:], ".")
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	core := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 0 {
			n = 0
		}
		core = append(core, n)
	}
	return core, pre
}

func comparePrerelease(a, b []string) int {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	if len(a) == 0 {
		return 1 // 正式版高于预发布
	}
	if len(b) == 0 {
		return -1
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		na, erra := strconv.Atoi(a[i])
		nb, errb := strconv.Atoi(b[i])
		switch {
		case erra == nil && errb == nil:
			if na != nb {
				if na > nb {
					return 1
				}
				return -1
			}
		case erra == nil:
			return -1 // 数字标识符低于字母数字标识符
		case errb == nil:
			return 1
		default:
			if a[i] != b[i] {
				if a[i] > b[i] {
					return 1
				}
				return -1
			}
		}
	}
	if len(a) > len(b) {
		return 1
	}
	if len(a) < len(b) {
		return -1
	}
	return 0
}
