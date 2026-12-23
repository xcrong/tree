// Package tools 是 agent 工具执行：read/ls/write/edit/grep/find 走文件工具，exec 走 shell.go。
// 全放行无审批，无路径禁区（对齐 pi：工具跑在启动用户 OS 权限上，以 OS 权限为准，见 resolveFor）。
//
// 本包权限策略（用户拍板，类似 pi）：全自动放行，无审批。
//
//   - read/ls/write/exec 默认全过，不弹 approval_required。
//   - spawn 按读处理（ReadOnly=true）：只建 SubThread 不碰盘、不拿写锁、不写 Diff，终态回摘要由父验收。
//   - 无路径禁区（对齐 pi）：工具跑在启动用户 OS 权限上，内外皆允许，以 OS 权限为准；
//     路径口径见 exec.go resolveFor（与 read 共用 ~ / file:// 归一化，相对路径锚 CWD + Clean，读写一致；
//     read/ls/grep/find 另做候选拼写变体探测）。
//
// 权限位口径：用户产物 0644（目录 0755，见 write.go runWrite），密钥/Thread 数据/日志 0600
// （目录 0700，见 internal/domain store / logging）：用户可读产物宽松，敏感落盘从严。
package tools
