// 新建项目弹窗：标题输入 + 目录显示（空=不绑定当临时会话）+ 选择目录按钮。
// 目录选择复用 WorkspaceDialog 做嵌套目录选择器（不重写浏览器逻辑）：
// 点“选择目录”打开内层 WorkspaceDialog，确认回填 path；点“清除”回到不绑定。
// 样式复用 set-*/btn-*/dialog，不新起视觉体系；失败行内展示 error 原文。
import { useState } from "react";
import WorkspaceDialog from "./WorkspaceDialog";

export interface BranchConfirm {
  title: string;
  path?: string;
}

export default function BranchDialog({
  saving = false,
  error = "",
  onConfirm,
  onCancel,
}: {
  saving?: boolean;
  error?: string;
  onConfirm: (input: BranchConfirm) => void;
  onCancel: () => void;
}) {
  // 标题空由后端回退（已绑定取 path Base，未绑定取“临时会话”）。
  const [title, setTitle] = useState("");
  // 空=不绑定当临时会话；非空须绝对路径（WorkspaceDialog 已校验）。
  const [path, setPath] = useState("");
  // 嵌套目录选择器开关：true 时盖一层 WorkspaceDialog。
  const [pickerOpen, setPickerOpen] = useState(false);
  const [localError, setLocalError] = useState("");

  const handleConfirm = () => {
    if (saving) return;
    const p = path.trim();
    if (p !== "" && !p.startsWith("/")) {
      setLocalError("须为绝对路径");
      return;
    }
    setLocalError("");
    onConfirm({ title: title.trim(), ...(p !== "" ? { path: p } : {}) });
  };

  const showError = localError !== "" ? localError : error;

  return (
    <div className="dialog-mask" onClick={onCancel}>
      <div
        className="dialog"
        role="dialog"
        aria-label="新建项目"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="set-wrap">
          <div className="set-head">
            <h3 className="set-h">新建项目</h3>
            <button className="btn-ghost" onClick={onCancel}>
              取消
            </button>
          </div>
          <p className="set-note">目录为空即不绑定，当临时会话用；绑定后会话工作区由项目快照派生。</p>
          <div className="set-form">
            <label className="set-field">
              项目名（空=自动取目录名或“临时会话”）
              <input
                className="set-input"
                value={title}
                placeholder="项目名"
                onChange={(e) => setTitle(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") handleConfirm();
                }}
              />
            </label>
            <div className="set-field">
              <span className="set-label">绑定目录</span>
              {path !== "" ? (
                <span className="set-mono" style={{ fontSize: 12, wordBreak: "break-all" }}>
                  {path}
                </span>
              ) : (
                <span className="set-meta">未绑定（临时会话）</span>
              )}
              <div className="set-row">
                <button className="btn-ghost" onClick={() => setPickerOpen(true)} disabled={saving}>
                  选择目录
                </button>
                {path !== "" && (
                  <button className="btn-ghost" onClick={() => setPath("")} disabled={saving}>
                    清除
                  </button>
                )}
              </div>
            </div>
          </div>
          {showError !== "" && <div className="set-error">{showError}</div>}
          <div className="set-row">
            <button className="btn-primary" onClick={handleConfirm} disabled={saving}>
              {saving ? "新建中…" : "新建项目"}
            </button>
            <button className="btn-ghost" onClick={onCancel}>
              取消
            </button>
          </div>
        </div>
      </div>
      {pickerOpen && (
        <WorkspaceDialog
          initialPath={path}
          confirmLabel="选定"
          onConfirm={(p) => {
            setPath(p);
            setPickerOpen(false);
          }}
          onCancel={() => setPickerOpen(false)}
        />
      )}
    </div>
  );
}
