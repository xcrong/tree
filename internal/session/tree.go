package session

import "fmt"

// Branch 是 tree 唯一的筐+活一体节点。
// Depth 0=Branch根筐（只调度，不跑LLM），1=Session，2=SubSession。
// Project/Thread 概念已吃掉：单 Workspace 即旧 Project，多 Workspace 即旧 Thread。
const (
	MaxDepth       = 2
	MaxRunningSubs = 4
)

// DefaultGoal 是新建会话不填标题时的默认名：首轮完成前占位，
// 首轮成功后由 Engine 按首条 user 消息自动改写（见 loop.go）。
const DefaultGoal = "NewThread"

type Status string

const (
	StatusPending          Status = "pending"
	StatusRunning          Status = "running"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusSucceeded        Status = "succeeded"
	StatusFailed           Status = "failed"
	StatusCancelled        Status = "cancelled"
	StatusArchived         Status = "archived"
)

type SessionKind string

const (
	KindWorker   SessionKind = "worker"   // 实现，全工具，可再开子
	KindScout    SessionKind = "scout"    // 搜集，ReadOnly，禁 spawn
	KindReviewer SessionKind = "reviewer" // 审 Diff，出 verdict，不自动合回
)

// Workspace 是范围不是拷贝。全 Branch 共享同一份磁盘 checkout。
type Workspace struct {
	Path     string
	Repo     string   // git remote 指纹，搬家后 Locate 用
	Scope    []string // 允许的路径前缀，空=全仓
	ReadOnly bool
}

// Block/Message 是内部统一表示，三协议只做转换（见 AGENTS.md §3）。
// 思考三类与 providers.Block 同口径：reasoning=原文，reasoning_summary=摘要（Text），
// reasoning_encrypted=加密原文（Text 恒空）；Signature/Encrypted/Redacted 为后端透传
// 续链字段（anthropic 签名 / responses encrypted_content / anthropic redacted data），
// 落盘保留但永不下发前端（transport.toBranch 剥离）。
type Block struct {
	Kind      string // text|reasoning|reasoning_summary|reasoning_encrypted|toolcall|toolresult|dispatch|done（dispatch=父会话派发给子分支的首条指令，按 user 文本透传；done=子终态回父的一行完成提示，Name=子分支ID供跳转，Text=完整结果供 provider 消费，展示层只取首行）
	Text      string
	ToolID    string
	Name      string
	Args      string
	IsErr     bool
	Signature string // anthropic thinking signature（仅后端透传；旧盘文件的同值曾借 Args 存）
	Encrypted string // responses encrypted_content（仅后端透传）
	Redacted  string // anthropic redacted_thinking data（仅后端透传）
}

type Message struct {
	Role   string // user|assistant|tool
	Blocks []Block
}

type Branch struct {
	ID         string
	ParentID   string
	Children   []string
	Depth      int // 0/1/2
	Kind       SessionKind
	Goal       string
	Status     Status
	Messages   []Message
	Summary    string
	Diff       []byte
	Verdict    string // reviewer 专用：approve / request_changes
	Workspaces []Workspace
	ProviderID string // 显式绑定供应商 ID（空=运行时按 kind 默认/全局回落）
	Model      string // 显式绑定模型（空=同回落；provider 构造钉死模型时由 ChatReq.Model 覆盖）
}

// ValidateDepth 禁止超过两级会话。只看 Depth/Kind，不看 Status：
// archived 是封存态，不改变层级语义。
// Depth0 根筐只调度不跑 LLM，Kind 必须为空；Depth>0 为真实会话，Kind 必须非空
// （空 Kind 逃逸会绕过 worker/scout/reviewer 的权限划分，默认拒绝）。
func (b *Branch) ValidateDepth() error {
	if b.Depth < 0 || b.Depth > MaxDepth {
		return fmt.Errorf("depth %d 越界，最大 %d", b.Depth, MaxDepth)
	}
	if b.Depth == 0 && b.Kind != "" {
		return fmt.Errorf("Depth0 根筐不跑 LLM，Kind 必须为空")
	}
	if b.Depth > 0 && b.Kind == "" {
		return fmt.Errorf("Depth%d 会话 Kind 不能为空", b.Depth)
	}
	return nil
}

// CanSpawn 只有 worker 且 Depth<2 能开子。Depth2 按钮灰掉。
// Depth0 根筐只调度不跑 LLM，spawn 出 Depth1 由 Engine.Spawn 保证。
// 已归档分支禁 spawn（灰掉）：归档是封存，须先取消归档。
func (b *Branch) CanSpawn() error {
	if b.Status == StatusArchived {
		return fmt.Errorf("已归档分支禁止再开子，请先取消归档")
	}
	if b.Depth >= MaxDepth {
		return fmt.Errorf("已到最大深度 %d，禁止再 spawn", MaxDepth)
	}
	if b.Depth > 0 && (b.Kind == KindScout || b.Kind == KindReviewer) {
		return fmt.Errorf("%s 禁止再开子", b.Kind)
	}
	return nil
}

// DefaultCWD 工具缺路径时用第一个可写 Workspace。
func (b *Branch) DefaultCWD() (string, error) {
	for _, w := range b.Workspaces {
		if !w.ReadOnly && w.Path != "" {
			return w.Path, nil
		}
	}
	return "", fmt.Errorf("无可写 Workspace，跨仓必须显式指路径")
}

// CheckRunningLimit 同父下同时 running 上限 4，第 5 个拒绝。
// 无真队列：调用方收到错误请稍后重试（由 UI 提示，不阻塞排队）。
func CheckRunningLimit(running int) error {
	if running >= MaxRunningSubs {
		return fmt.Errorf("同父 running 已满 %d，请稍后重试", MaxRunningSubs)
	}
	return nil
}
