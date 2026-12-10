// Package tools 是 agent 工具执行：read/list/write/edit/grep 走文件工具，exec 走 shell.go。
// 全放行无审批；唯一硬拦是写越界（写只限 Workspace 内或临时目录；纯读全放开，见 resolveFor）。
package tools
