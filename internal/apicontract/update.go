package apicontract

// 更新相关的 DTO 真源下沉本包：updater（CLI 与桌面壳共用的更新核心）产出这两种回包，
// transport（Updater 接口与 /api/version|/api/update|/api/rollback 路由）消费它们。
// 下沉后 updater 与 transport 只同向依赖 apicontract，不再有 updater → transport 的反向依赖。
// transport 侧保留类型别名，引用面不变。

// UpdateInfo 是 GET /api/version 的回包（小驼峰键）。
type UpdateInfo struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	HasUpdate      bool   `json:"hasUpdate"`
	Cached         bool   `json:"cached"`
	CanRollback    bool   `json:"canRollback"`
	ReleaseName    string `json:"releaseName,omitempty"`
	ReleaseBody    string `json:"releaseBody,omitempty"`
	ReleaseURL     string `json:"releaseURL,omitempty"`
	PublishedAt    string `json:"publishedAt,omitempty"`
	Warning        string `json:"warning,omitempty"`
}

// UpdateResult 是 POST /api/update 与 POST /api/rollback 的回包。
type UpdateResult struct {
	Updated         bool   `json:"updated"`
	Version         string `json:"version,omitempty"`
	AlreadyUpToDate bool   `json:"alreadyUpToDate,omitempty"`
	Message         string `json:"message,omitempty"`
}
