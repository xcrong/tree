// Package engine 是 agent 运行核：Branch/Thread/SubThread 调度 + runLoop 单步串行。
// 组装只在 cmd/tree/main.go 发生；对外经 transport/http 暴露，不直连 UI。
package engine
