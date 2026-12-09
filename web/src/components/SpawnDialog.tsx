// 开子会话弹窗：替代 App.handleSpawn 里 window.prompt 两连。
// title/task/kind 下拉/provider 下拉可选“跟随默认”+model 文本可选；
// 确认后透传 providerId/model，取消不发送。kind 默认 worker。

import { useState } from "react";
import type { ProviderInfo, ThreadKind } from "../types";

const SPAWN_KINDS: ThreadKind[] = ["worker", "scout", "reviewer"];

export interface SpawnConfirm {
  title: string;
  task: string;
  kind: ThreadKind;
  providerId?: string;
  model?: string;
}

export default function SpawnDialog({
  threadId,
  threadTitle,
  defaultProviderId,
  defaultModel,
  providers,
  onConfirm,
  onCancel,
}: {
  threadId: string;
  threadTitle: string;
  defaultProviderId?: string;
  defaultModel?: string;
  providers: ProviderInfo[];
  onConfirm: (input: SpawnConfirm) => void;
  onCancel: () => void;
}) {
  const [title, setTitle] = useState("");
  const [task, setTask] = useState("");
  const [kind, setKind] = useState<ThreadKind>("worker");
  // 空串=“跟随默认”（不透传 providerId）。
  const [providerId, setProviderId] = useState("");
  const [model, setModel] = useState("");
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
      ...(providerId !== "" ? { providerId } : {}),
      ...(model.trim() !== "" ? { model: model.trim() } : {}),
    });
  };

  const followHint = "跟随默认（后端按所选 kind/父 Thread/全局回落，空=不透传）";
  // 选中 provider 的 models 候选（空则其 model），空=跟随不限制。
  const selected = providers.find((p) => p.id === providerId);
  const modelOptions: string[] = [];
  {
    const seen = new Set<string>();
    for (const m of selected?.models ?? []) {
      if (m && !seen.has(m)) {
        seen.add(m);
        modelOptions.push(m);
      }
    }
    if (selected?.model) {
      if (!seen.has(selected.model)) modelOptions.push(selected.model);
    }
  }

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
          <label className="set-field">
            provider（{followHint}）
            <select
              className="set-input"
              value={providerId}
              onChange={(e) => setProviderId(e.target.value)}
            >
              <option value="">跟随默认</option>
              {providers.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.id}
                </option>
              ))}
            </select>
          </label>
          <label className="set-field">
            model（空=跟随）
            <input
              className="set-input"
              value={model}
              placeholder="留空=跟随默认"
              list="spawn-model-list"
              onChange={(e) => setModel(e.target.value)}
            />
            <datalist id="spawn-model-list">
              {modelOptions.map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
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
