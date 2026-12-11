// Package prompt 集中管理 tree agent 的各类提示词。
//
// 目前收拢最小可用集（engine 原散落实现原样搬入，只改导出名）：
//   - AGENTS.md 说明注入并包成 <project_context>（instructions.go）
//   - skills 清单注入与 system 组装（skills.go）
//   - 斜杠命令清单注入与展开（commands.go）：.agents/commands/*.md，/name 由后端展开成全文
//   - 薄底座：preamble(主子有别)/tools(spawn置顶)/dispatch(仅主worker)/rules/cwd 组装（system.go，docs 留 TODO 待补）
//   - 子会话标题前缀与 wakeParent 回抛模板（subthread.go）
//
// 约定：prompt 只依赖 session（Workspace），不依赖 engine/tools/transport，
// engine 单向依赖 prompt，避免循环。工具描述仍留在 tools/registry.go，本版不收。
package prompt
