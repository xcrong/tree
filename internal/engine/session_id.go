package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// sessionIDFor 由本实例盐 + th_ ID 稳定派生出对外会话标识：sha256 前 12 字节的 24 位小写十六进制
// （与 BSON ObjectId 同形）。th_ ID 本身不外发：它是 Tree 内部编号，带下划线的值在部分网关/代理上
// 会被丢或校验；盐挡两台机器/两个库的同号 Thread 撞出同一个会话 id（共用网关时会掉进同一个渠道
// 亲和桶）。同盐同 Thread 跨重启、跨轮恒定，Thread 换了（fork/新 Thread/SubThread）自然换新值。
func sessionIDFor(salt, threadID string) string {
	sum := sha256.Sum256([]byte("tree-session-id:" + salt + ":" + strings.TrimSpace(threadID)))
	return hex.EncodeToString(sum[:12])
}

// randomSessionSalt 生成进程内临时盐（16 字节十六进制）：无状态库（headless/单测）时的兜底，
// 保证跨机器/跨进程不撞，但重启即换（无持久化本就无跨重启的 Thread 身份可言）。
func randomSessionSalt() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

// sessionID 返回本 Engine 该 Thread 的对外会话标识（带实例盐）。
func (e *Engine) sessionID(threadID string) string {
	salt, _ := e.sessionSalt.Load().(string)
	return sessionIDFor(salt, threadID)
}

// ensureSessionSalt 装盐（写一次）：状态库给了就用库里的持久盐（首次读时生成落盘），
// 否则用进程内随机盐。由 SetStoreDir 在打开状态库后调用；库读不出也退回随机盐，不因盐挡住启动。
func (e *Engine) ensureSessionSalt(st *domain.StateStore) {
	if st != nil {
		if salt, err := st.InstanceSalt(); err == nil && salt != "" {
			e.sessionSalt.Store(salt)
			return
		}
	}
	if _, ok := e.sessionSalt.Load().(string); ok {
		return
	}
	e.sessionSalt.Store(randomSessionSalt())
}
