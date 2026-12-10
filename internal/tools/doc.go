// Package tools 是 agent 工具执行：read/list/write/edit/grep 走文件工具，exec 走 shell.go。
// 全放行无审批，无路径禁区（对齐 pi：工具跑在启动用户 OS 权限上，以 OS 权限为准，见 resolveFor）。
package tools
