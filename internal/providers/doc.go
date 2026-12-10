// Package providers 是三协议供应商：chat / responses / anthropic 只做协议转换，
// 内部统一用 Block/Message/Usage 表示；流式唯一读取口见 scanSSECtx，骨架收敛见 scanCollectUsage。
package providers
