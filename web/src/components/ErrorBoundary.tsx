import { Component, type ReactNode } from "react";
import { t } from "../i18n";
import { log } from "../log";
import { isChunkLoadError, tryBuildReload } from "../utils/webBuild";
import PixelTree from "./PixelTree";
import ui from "./ui.module.css";
import shellStyles from "./shell.module.css";

interface BoundaryState {
  error: Error | null;
  chunkFailed: boolean;
}

// 渲染期异常兜底：记日志后展示可恢复的兜底页（不白屏），「重新加载」整页刷新回到干净状态。
// 动态 import 失败另走一次性自愈刷新；被防循环拦下时引导用户手刷。
export default class ErrorBoundary extends Component<{ children: ReactNode }, BoundaryState> {
  state: BoundaryState = { error: null, chunkFailed: false };

  static getDerivedStateFromError(error: Error): BoundaryState {
    return { error, chunkFailed: isChunkLoadError(error?.message ?? "") };
  }

  componentDidCatch(error: Error, info: { componentStack?: string }): void {
    log.error("react_boundary", "渲染异常已兜底", error);
    if (info.componentStack) log.error("react_boundary", info.componentStack);
    if (isChunkLoadError(error?.message ?? "")) tryBuildReload("ErrorBoundary");
  }

  render(): ReactNode {
    if (this.state.error != null) {
      return (
        <div className={shellStyles.brandEmpty} role="alert" style={{ padding: 24 }}>
          <div className={ui.setRow}>
            <span className={shellStyles.brandMark} aria-hidden="true"><PixelTree kind="oak" scale={1.5} /></span>
            <span className={ui.setH}>TreeAgent</span>
          </div>
          <p>{this.state.chunkFailed ? t("界面已更新，请点重新加载") : t("界面出了点问题，已记录到日志。")}</p>
          <p className={shellStyles.brandEmptyDetail}>{this.state.error.message}</p>
          <button type="button" className={ui.btnGhost} onClick={() => window.location.reload()}>
            {t("重新加载")}
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}
