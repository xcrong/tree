import { Component, type ReactNode } from "react";
import { log } from "../log";

// 渲染期异常兜底：记日志后展示可恢复的兜底页（不白屏），「重新加载」整页刷新回到干净状态。
export default class ErrorBoundary extends Component<
  { children: ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error): { error: Error } {
    return { error };
  }

  componentDidCatch(error: Error, info: { componentStack?: string }): void {
    log.error("react_boundary", "渲染异常已兜底", error);
    if (info.componentStack) log.error("react_boundary", info.componentStack);
  }

  render(): ReactNode {
    if (this.state.error != null) {
      return (
        <div className="empty" role="alert" style={{ padding: 24 }}>
          <p>界面出了点问题，已记录到日志。</p>
          <p>{this.state.error.message}</p>
          <button type="button" className="btn-ghost" onClick={() => window.location.reload()}>
            重新加载
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}
