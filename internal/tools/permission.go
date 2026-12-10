package tools

// 本包权限策略（用户拍板，类似 pi）：全自动放行，无审批。
//
// - read/list/write/exec 默认全过，不弹 approval_required。
// - spawn 按读处理（ReadOnly=true）：只建会话不碰盘、不拿写锁、不写 Diff，终态回摘要由父验收。
// - 唯一硬拦是写越界（写只限 Workspace 内或临时目录，纯读全放开），这是范围不是审批，见 exec.go resolveFor。
// - Engine.Approve 保留签名但为 no-op；StatusAwaitingApproval 保留枚举，loop 永不进入。
//
// 权限位口径：用户产物 0644（目录 0755，见 exec.go runWrite），密钥/会话/日志 0600
// （目录 0700，见 session store / logging）：用户可读产物宽松，敏感落盘从严。
