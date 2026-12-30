package apicontract

// ProviderInfo 是 GET /api/providers 的一项：当前值标 Current。
// kind/baseUrl/keySource/model/modelProfiles 仅描述配置
// （keySource 为来源描述，永不含明文；model 为当前/推荐模型，非独立配置项）。
type ProviderInfo struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind,omitempty"`
	BaseURL       string            `json:"baseUrl,omitempty"`
	KeySource     string            `json:"keySource,omitempty"`
	Model         string            `json:"model,omitempty"`
	ModelProfiles []ModelProfileDTO `json:"modelProfiles,omitempty"`
	Current       bool              `json:"current"`
}

// ModelProfileDTO 是单模型结构化档案的传输形态。
// contextTokens/maxOutputTokens 为 0 表示未知（省略）；
// parallelToolCalls/systemPromptUpdates/vision 为 nil 表示未声明（省略）；
// vision nil=运行时默认支持视觉，false=明确不支持（不附加本地图像帧）。
type ModelProfileDTO struct {
	ID string `json:"id"`
	// Kind 是该模型端点格式（chat|responses|anthropic）；空=跟随供应商默认 kind。
	Kind                string   `json:"kind,omitempty"`
	ContextTokens       int      `json:"contextTokens,omitempty"`
	MaxOutputTokens     int      `json:"maxOutputTokens,omitempty"`
	ThinkingOptions     []string `json:"thinkingOptions,omitempty"`
	ParallelToolCalls   *bool    `json:"parallelToolCalls,omitempty"`
	SystemPromptUpdates *bool    `json:"systemPromptUpdates,omitempty"`
	Vision              *bool    `json:"vision,omitempty"`
}

// ProviderWrite 是 POST/PUT /api/providers 的写入体（不含 providers 依赖）。
// 更新时三 Key 全空=保持原样；ModelProfiles 为指针语义：
// 未传（nil）=保持原样，传了=整体替换（空数组清空档案，后端 400）。
// Kind 同为指针：未传（nil）=保持原供应商默认；显式空字符串=清除默认（自动，逐模型指定）；传值=覆盖。
// 模型不在此写：当前模型只经 POST /api/providers/current 与 [defaults].model 落盘。
type ProviderWrite struct {
	ID            string             `json:"id"`
	Kind          *string            `json:"kind"`
	BaseURL       string             `json:"baseUrl"`
	ModelProfiles *[]ModelProfileDTO `json:"modelProfiles,omitempty"`
	APIKey        string             `json:"apiKey,omitempty"`
	APIKeyEnv     string             `json:"apiKeyEnv,omitempty"`
	APIKeyFile    string             `json:"apiKeyFile,omitempty"`
}

// KindDefaultDTO 是 defaults.master / defaults.kinds.<kind> 的供应商+模型引用。
type KindDefaultDTO struct {
	Provider       string `json:"provider,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
}

// DefaultsInfo 是 GET/PUT /api/config/defaults 的 DTO。
// Provider/Model 是底栏当前选择（重启恢复）；Master 是主线程默认（仅影响新建 Thread，未设省略）；
// Kinds 是 SubThread 工种默认；LLMJudgeContinue 是实验性 LLM 二判续跑开关（[defaults].llm_judge_continue，缺省 false=关）；
// AutoThinkingEffort 是每 turn 自动判定思考强度开关（[defaults].auto_thinking_effort，缺省 false=关）；
// RetryEnabled 是可恢复错误自动重试开关（[defaults].retry_enabled，缺省 true=开）；
// 指针语义：GET 恒返当前值，PUT 缺省（nil）=保持原值，免得旧前端一次保存默默关掉重试。
// ValidEfforts 是 domain.ValidEfforts 下发的有效思考档位真源（只读展示字段，PUT 忽略）。
type DefaultsInfo struct {
	Provider           string                    `json:"provider"`
	Model              string                    `json:"model,omitempty"`
	Master             *KindDefaultDTO           `json:"master,omitempty"`
	LLMJudgeContinue   bool                      `json:"llmJudgeContinue"`
	AutoThinkingEffort bool                      `json:"autoThinkingEffort"`
	RetryEnabled       *bool                     `json:"retryEnabled,omitempty"`
	Kinds              map[string]KindDefaultDTO `json:"kinds,omitempty"`
	ValidEfforts       []string                  `json:"validEfforts,omitempty"`
}

// ModelDetailDTO 是模型发现详情：是否支持思考及档位，外加上下文与输出上限
// （供应商未返回时后端填 300000/32000 默认）。DisplayName/模态/工具/免费/原生端点为网关扩展展示字段，不落盘。
// Vision 为三态：nil=供应商未说明图像能力（默认支持）；true/false=明确声明。
type ModelDetailDTO struct {
	Model            string   `json:"model"`
	DisplayName      string   `json:"displayName,omitempty"`
	Reasoning        bool     `json:"reasoning"`
	ReasoningLevels  []string `json:"reasoningLevels,omitempty"`
	ContextTokens    int      `json:"contextTokens,omitempty"`
	MaxOutputTokens  int      `json:"maxOutputTokens,omitempty"`
	InputModalities  []string `json:"inputModalities,omitempty"`
	OutputModalities []string `json:"outputModalities,omitempty"`
	ToolCall         *bool    `json:"toolCall,omitempty"`
	Free             bool     `json:"free,omitempty"`
	NativeEndpoints  []string `json:"nativeEndpoints,omitempty"`
	Vision           *bool    `json:"vision,omitempty"`
}

// ToolInfo 是工具开关页的单个已注册工具（GET /api/config/tools）。
// Disabled 取自运行时 [tools] 禁用快照；ReadOnly 为工具注册表的只读标记。
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Disabled    bool   `json:"disabled"`
}

// ToolsState 是 GET/PUT /api/config/tools 的回包。
// Disabled 是全量禁用名单（归一排序），含未注册名（如尚未连接的 MCP 工具），
// 不局限于 ToolCatalog 中的已注册工具。
type ToolsState struct {
	Tools    []ToolInfo `json:"tools"`
	Disabled []string   `json:"disabled"`
}

// ProviderModelsResult 是 GET /api/providers/{id}/models 的回包。
type ProviderModelsResult struct {
	Models  []string         `json:"models"`
	Source  string           `json:"source"` // upstream|configured
	Error   string           `json:"error,omitempty"`
	Details []ModelDetailDTO `json:"details,omitempty"`
}

// WorkspaceEntry 是工作区目录列表的一项：Path/Name 均为相对工作区根（"/" 分隔），
// 绝对路径目录列表下 Path 为绝对路径。
type WorkspaceEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	IsDir  bool   `json:"isDir"`
	Size   int64  `json:"size,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// WorkspaceDir 是工作区一次目录浏览的回包：相对路径时 Path/Parent 相对根（根为 ""），
// 绝对路径时 Path/Parent 为绝对路径（根目录的 Parent 为 ""）；
// Entries 目录在前文件在后、按名大小写不敏感排序；Truncated 表示超过 limit 被截断。
type WorkspaceDir struct {
	Path      string           `json:"path"`
	Parent    string           `json:"parent"`
	Entries   []WorkspaceEntry `json:"entries"`
	Truncated bool             `json:"truncated"`
}

// WorkspaceFile 是工作区只读文件内容：Kind 为 text|image|binary|too_large，
// 非 text 不带 Text；too_large/binary/image 仅回元信息。
type WorkspaceFile struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	Text string `json:"text,omitempty"`
}

// WorkspacePathInfo 是工作区相对路径或允许的绝对路径（用户家目录与临时目录）的存在性判定
// （打开路径 chip 时决定开文件 Tab、开目录浏览还是提示/退化）：
// Kind 为 file|dir|missing|denied，Path 相对工作区根（绝对路径回绝对路径）。
type WorkspacePathInfo struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// WorkspacePathBatch 是 POST /api/threads/{id}/paths 的响应：一次批量判多条相对路径的存在性，
// 供前端把确认 missing 的路径 chip 退化成普通文本（不再高亮、不可点）。
type WorkspacePathBatch struct {
	Items []WorkspacePathInfo `json:"items"`
}
