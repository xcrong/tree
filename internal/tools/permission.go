package tools

// 本包权限策略（用户拍板，类似 pi）：全自动放行，无审批。
//
// - read/list/write/exec 默认全过，不弹 approval_required。
// - 唯一硬拦是 Scope 越界（路径不在 Workspace 范围内），这是范围不是审批，见 exec.go resolvePath。
// - Engine.Approve 保留签名但为 no-op；StatusAwaitingApproval 保留枚举，loop 永不进入。
