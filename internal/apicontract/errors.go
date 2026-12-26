// Package apicontract 是 HTTP 边界的底层共享包：transport 定义接口与状态码分流，
// providerctl/engine/providers 产出 DTO 与错误，两侧只同向依赖本包，
// 消除 providerctl 反向 import transport 与靠中文文案子串定 HTTP 状态码的隐式契约。
package apicontract

import "errors"

// 状态码哨兵：transport.statusFor 只按 errors.Is 分流，不按中文文案子串定码。
// Error() 刻意为空，%w 包裹后不改动既有中文错误文本，只提供 errors.Is 可辨的语义标记；
// 生产者把哨兵接在原句末（"...%w"），文案逐字不变且状态码不再受改文案影响。
var (
	ErrNotFound = errors.New("")
	ErrConflict = errors.New("")
	// ErrStorage 是内部存储读错（状态库大字段/消息流懒载入失败等，可重试）：
	// 会话本身存在，绝不能伪装成 ErrNotFound（404 会让前端以为会话被删）。
	// transport.statusFor 把它映射为 503，其余未包装哨兵的业务错仍按 400。
	ErrStorage = errors.New("")
)

// 供应商/更新业务哨兵，供 ProviderStore/Updater 实现按 %w 包装，
// transport 按 errors.Is 分流状态码（真源下沉，语义与旧 transport 同名哨兵一致）。
var (
	ErrUnknownProvider    = errors.New("未知供应商")
	ErrModelNotInProfiles = errors.New("模型不在供应商的模型档案中")
	ErrProviderBuild      = errors.New("构建供应商失败")
	// ErrProviderInUse 是 DELETE 拒绝（当前供应商/删空/被全局默认或 defaults.kinds 引用）。
	ErrProviderInUse = errors.New("供应商正在被引用")
	ErrNoBackup      = errors.New("没有可回滚的备份（未找到 .backup 文件，可能尚未更新过）")
)
