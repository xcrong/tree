import { useCallback, useEffect, useRef, useState } from "react";
import { getGitStatus, getThreadContext, gitPull, gitPush, toErrorMessage } from "../api/client";
import { log } from "../log";
import type { ContextInfo, GitStatusInfo } from "../types";
import { usePolling } from "./usePolling";
import { snapshotForThread } from "./gitContextSnap";

// 底栏 git 一眼状态 + 容量树轮询与推拉：选中 Thread 维度，失败不清旧值防底栏闪烁。
// 但“防闪烁”只限同一 Thread 内；tid 不匹配（切 Thread）必须视为无数据，见 gitStatus/ctxInfo。
export function useGitContextPolling({
  online,
  selectedThreadId,
}: {
  online: boolean;
  selectedThreadId: string;
}) {
  // 底栏 git 一眼状态：按选中 Thread id 轮询 GET /api/threads/{id}/git（后端 3s 缓存，前端 5s 一轮）。
  // 非仓/离线/未选中置 null 即隐藏该段；失败静默不清旧值，避免同一 Thread 底栏闪烁。
  // 离线/未选中时渲染期派生 null（不在 effect 里同步清零，set-state-in-effect）。
  // 切 Thread 时 tid 不匹配即视为无数据，等新一轮收敛：不把 A 的分支/计数/推拉按钮挂到 B 上。
  const [gitSnap, setGitSnap] = useState<{ tid: string; v: GitStatusInfo | null }>({ tid: "", v: null });
  const gitStatus =
    online && selectedThreadId ? snapshotForThread(gitSnap, selectedThreadId) : null;
  // 底栏容量树：选中变化即拉一次 + 5s 轮询 GET /api/threads/{id}/context（后端即将提供）。
  // 未就绪/离线/未选中置 null（空心树 + “—”）；失败不清旧值，同样只限同一 Thread 防闪烁。
  const [ctxSnap, setCtxSnap] = useState<{ tid: string; v: ContextInfo | null }>({ tid: "", v: null });
  const ctxInfo =
    online && selectedThreadId ? snapshotForThread(ctxSnap, selectedThreadId) : null;
  // 推拉飞行态：非空时底栏两按钮都禁用，防并发（后端单 workspace 串行）。
  const [gitBusy, setGitBusy] = useState<"push" | "pull" | null>(null);
  const gitBusyRef = useRef<"push" | "pull" | null>(null);
  // 推拉结果短提示：成功/失败文案，5 秒后自动消失（纯展示，不进 backend 文案）。
  const [gitNotice, setGitNotice] = useState<{ ok: boolean; text: string } | null>(null);

  // 底栏两段清零已改渲染期派生（见 gitSnap/ctxSnap 处），这里不再同步清零。

  // 底栏 git 轮询：选中变化即刷一次 + 5s 一轮 + 窗口聚焦刷（切回来看最新）。
  // 后端按 path 3s 缓存，大仓也不轰；tool 跑完/切分支靠下一轮收敛，不另订阅 SSE。
  // 失败不清旧值（比如 git 二进制缺失的瞬间抖动），下轮再试。
  usePolling(online && !!selectedThreadId, 5000, selectedThreadId, (current) => {
    getGitStatus(selectedThreadId)
      .then((g) => { if (current()) setGitSnap({ tid: selectedThreadId, v: g.isGit ? g : null }); })
      .catch((e) => log.warn("app.git_status_poll_failed", "Git 状态轮询失败，保留旧值 thread=" + selectedThreadId, e));
  });

  // 底栏容量轮询：与 git 段同节奏。后端契约未上线前请求可能 404/501：
  // 失败静默保留旧值（或空态），不编假数据、不闪空树。
  usePolling(online && !!selectedThreadId, 5000, selectedThreadId, (current) => {
    getThreadContext(selectedThreadId)
      .then((c) => { if (current()) setCtxSnap({ tid: selectedThreadId, v: c }); })
      .catch((e) => log.warn("app.context_poll_failed", "底栏容量轮询失败，保留旧值 thread=" + selectedThreadId, e));
  });

  // 推拉结果 5s 自动消失：新结果重开计时，旧 timer 清掉防串台。
  useEffect(() => {
    if (!gitNotice) return;
    const t = window.setTimeout(() => setGitNotice(null), 5000);
    return () => window.clearTimeout(t);
  }, [gitNotice]);

  // 底栏推拉：飞行中禁用（后端同 workspace 串行，409 兜底）；
  // 成功用回包 git 直接刷底栏，不等下一轮 5s 轮询；失败原文展示在底栏 notice。
  const handleGitAction = useCallback(
    async (kind: "push" | "pull") => {
      // 同步 ref 守卫：连点两次在 state 提交前也能拦住（旧代码只读 state 可能双发）。
      if (!selectedThreadId || gitBusyRef.current) return;
      gitBusyRef.current = kind;
      setGitBusy(kind);
      setGitNotice(null);
      try {
        const r = kind === "push" ? await gitPush(selectedThreadId) : await gitPull(selectedThreadId);
        if (r.git) setGitSnap({ tid: selectedThreadId, v: r.git.isGit ? r.git : null });
        setGitNotice({ ok: true, text: r.message });
      } catch (e) {
        log.warn("app.git_action_failed", "Git 推拉失败 kind=" + kind + " thread=" + selectedThreadId, e);
        setGitNotice({ ok: false, text: toErrorMessage(e) });
      } finally {
        gitBusyRef.current = null;
        setGitBusy(null);
      }
    },
    [selectedThreadId],
  );

  return { gitStatus, ctxInfo, gitBusy, gitNotice, handleGitAction };
}
