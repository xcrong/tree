// 开子会话弹窗：title/task/kind；子模型只走设置 Subagents（工种值，空继承父），此处不选模型。
import { useState } from "react";
import type { ThreadKind } from "../types";

const SPAWN_KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];

export interface SpawnConfirm {
  title: string;
  task: string;
  kind: ThreadKind;
}

export default function SpawnDialog({
  threadId,
  threadTitle,
  onConfirm,
  onCancel,
}: {
  threadId: string;
  threadTitle: string;
  onConfirm: (input: SpawnConfirm) => void;
  onCancel: () => void;
}) {
  const [title, setTitle] = useState("");
  const [task, setTask] = useState("");
  const [kind, setKind] = useState<ThreadKind>("worker");
  const [error, setError] = useState("");

  const handleConfirm = () => {
    if (task.trim() === "") {
      setError("task 为空");
      return;
    }
    const defTitle = task.trim().slice(0, 30);
    const finalTitle = title.trim() === "" ? defTitle : title.trim();
    onConfirm({
      title: finalTitle,
      task: task.trim(),
      kind,
    });
  };

  return (
    <div className="dialog-mask" onClick={onCancel}>
      <div
        className="dialog"
        role="dialog"
        aria-label="开子会话"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="set-wrap">
        <div className="set-head">
          <h3 className="set-h">开子会话（父 Thread：{threadTitle || threadId}）</h3>
          <button className="btn-ghost" onClick={onCancel}>
            取消
          </button>
        </div>
        <p className="set-note">子模型走设置 Subagents（工种值，空继承父主模型），此处不选模型。</p>
        <div className="set-form">
          <label className="set-field">
            SubThread 指令
            <textarea
              className="set-input"
              value={task}
              rows={3}
              placeholder="要让 SubThread 做的事"
              onChange={(e) => setTask(e.target.value)}
            />
          </label>
          <label className="set-field">
            名字（空=按任务截断 30 字）
            <input
              className="set-input"
              value={title}
              placeholder={task.trim().slice(0, 30) || "SubThread 名字"}
              onChange={(e) => setTitle(e.target.value)}
            />
          </label>
          <label className="set-field">
            ThreadKind
            <select
              className="set-input"
              value={kind}
              onChange={(e) => setKind(e.target.value as ThreadKind)}
            >
              {SPAWN_KINDS.map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
          </label>
        </div>
        {error !== "" && <div className="set-error">{error}</div>}
        <div className="set-row">
          <button className="btn-primary" onClick={handleConfirm}>
            确认开子会话
          </button>
          <button className="btn-ghost" onClick={onCancel}>
            取消
          </button>
        </div>
      </div>
      </div>
    </div>
  );
}
