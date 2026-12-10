package session

// LimitSource 取值：档案真实值 profile / 200k 兜底 default / 无 provider 未知 unknown。
const (
	LimitSourceProfile = "profile"
	LimitSourceDefault = "default"
	LimitSourceUnknown = "unknown"
)

// ContextUsage 是底栏容量树用的上下文用量：与 buildReq 实际请求同口径的估算拆解。
// Used = System + Tools + History（History 含 Images）；Images 只是 History 的子项展示，
// 不另加进 Used，避免重复计数。Messages 为 req.Messages 条数（含首条 system）。
type ContextUsage struct {
	Used        int
	Limit       int
	System      int
	Tools       int
	History     int
	Images      int
	Messages    int
	Threshold   int
	Model       string
	ProviderID  string
	LimitSource string
}
