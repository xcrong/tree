// Package version 是 tree 版本的单一来源（构建时间版本，形如 2026.12.24.1：YYYY.MM.DD.N，N 为当日序号）。
//
// 仓库根 VERSION 供发布/打包工具读取，本包变量供二进制使用；
// 两处必须一致，由 version_test.go 校验（改版本时一起改，只改一处测试会红）。
// 也可用 -ldflags "-X github.com/xcrong/tree/internal/version.Version=2026.12.24.7" 覆盖。
package version

// Product 是出站 HTTP User-Agent 与 CLI 显示用的产品名。
const Product = "TreeAgent"

// Version 是当前程序版本，与仓库根 VERSION 文件保持一致。
var Version = "2027.01.01.10"

// UserAgent 返回出站请求统一 UA，按 RFC 9110 产品形态 Product/Version。
func UserAgent() string { return Product + "/" + Version }

// String 返回人读形态，如 "TreeAgent 2026.12.24.1"。
func String() string { return Product + " " + Version }
