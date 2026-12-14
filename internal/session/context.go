package session

// LimitSource 取值：档案真实值 profile / 200k 兜底 default / 无 provider 未知 unknown。
const (
	LimitSourceProfile = "profile"
	LimitSourceDefault = "default"
	LimitSourceUnknown = "unknown"
)

// ContextUsage 是底栏容量树用的上下文用量：Used 以服务端 usage 真值（上轮 InputTokens）为准，
// 首轮前无真值时回 0（未知不编数）；System/Tools/History/Images 不再本地估算，恒为 0，
// 前端只看 Used/Limit/Threshold/Messages。旧 buildReq 估算口径已删除。
// Messages 为 req.Messages 条数（含首条 system）。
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
