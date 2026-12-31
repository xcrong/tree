import { useCallback, useState } from "react";
import { getGitStatus, getThreadContext, gitPull, gitPush, toErrorMessage } from "../api/client";
import { t } from "../i18n";
import { log } from "../log";
import type { ContextInfo, GitStatusInfo } from "../types";
import { showToast } from "../utils/toast";
import { snapshotForThread } from "./gitContextSnap";
import type { GitBusyGate } from "./useGitBusyGate";
import { usePolling } from "./usePolling";

// 底栏 git 一眼状态 + 容量树轮询与推拉：选中 Thread 维度，失败不清旧值防底栏闪烁。
// 但“防闪烁”只限同一 Thread 内；tid 不匹配（切 Thread）必须视为无数据，见 gitStatus/ctxInfo。
// 推拉写操作共用 App 层注入的 gate（与 GitView 各页同一把闸门），结果反馈统一走全局 toast。
export function useGitContextPolling({
  online,
  selectedThreadId,
  gate,
  gitEnabled = true,
}: {
  online: boolean;
  selectedThreadId: string;
  /** App 层共享写操作闸门：底栏推拉与 GitView 写操作互斥（后端同 workspace 串行，防并发撞 409）。 */
  gate: GitBusyGate;
  /** 选中 Thread 无 workspace（如 Super Tree）时关 git 轮询，底栏 git 段恒隐藏；容量树轮询不受影响。 */
  gitEnabled?: boolean;
}) {
  // 底栏 git 一眼状态：按选中 Thread id 轮询 GET /api/threads/{id}/git（后端 3s 缓存，前端 5s 一轮）。
  // 非仓/离线/未选中置 null 即隐藏该段；失败静默不清旧值，避免同一 Thread 底栏闪烁。
  // 离线/未选中时渲染期派生 null（不在 effect 里同步清零，set-state-in-effect）。
  // 切 Thread 时 tid 不匹配即视为无数据，等新一轮收敛：不把 A 的分支/计数/推拉按钮挂到 B 上。
  const [gitSnap, setGitSnap] = useState<{ tid: string; v: GitStatusInfo | null }>({ tid: "", v: null });
  const gitStatus =
    online && gitEnabled && selectedThreadId ? snapshotForThread(gitSnap, selectedThreadId) : null;
  // 底栏容量树：选中变化即拉一次 + 5s 轮询 GET /api/threads/{id}/context（后端即将提供）。
  // 未就绪/离线/未选中置 null（空心树 + “—”）；失败不清旧值，同样只限同一 Thread 防闪烁。
  const [ctxSnap, setCtxSnap] = useState<{ tid: string; v: ContextInfo | null }>({ tid: "", v: null });
  const ctxInfo =
    online && selectedThreadId ? snapshotForThread(ctxSnap, selectedThreadId) : null;
  // 推拉飞行类型：仅 push/pull 飞行时有值（按钮标题“推送中…”并按类型保住正在跑的钮）；
  // 禁用/互斥看 gate.busy（共享闸门，含 Git 视图里的其它写操作）。
  const [gitAction, setGitAction] = useState<"push" | "pull" | null>(null);

  // 底栏两段清零已改渲染期派生（见 gitSnap/ctxSnap 处），这里不再同步清零。

  // 底栏 git 轮询：选中变化即刷一次 + 5s 一轮 + 窗口聚焦刷（切回来看最新）。
  // 后端按 path 3s 缓存，大仓也不轰；tool 跑完/切分支靠下一轮收敛，不另订阅 SSE。
  // 失败不清旧值（比如 git 二进制缺失的瞬间抖动），下轮再试。页面隐藏由 usePolling 统一跳过。
  usePolling(online && gitEnabled && !!selectedThreadId, 5000, selectedThreadId, (current) => {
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

  // 推拉执行：成功用回包 git 直接刷底栏，不等下一轮 5s 轮询；
  // 结果反馈统一走 toast（与 Git 视图写操作同载体），返回 true=执行且成功（Git 视图据此刷新自身数据）。
  const handleGitAction = useCallback(
    async (kind: "push" | "pull"): Promise<boolean> => {
      if (!selectedThreadId || !gate.tryStart()) return false;
      setGitAction(kind);
      try {
        const r = kind === "push" ? await gitPush(selectedThreadId) : await gitPull(selectedThreadId);
        if (r.git) setGitSnap({ tid: selectedThreadId, v: r.git.isGit ? r.git : null });
        showToast(r.message !== "" ? r.message : kind === "push" ? t("推送成功") : t("拉取成功"), "success");
        return true;
      } catch (e) {
        log.warn("app.git_action_failed", "Git 推拉失败 kind=" + kind + " thread=" + selectedThreadId, e);
        showToast(toErrorMessage(e), "error");
        return false;
      } finally {
        setGitAction(null);
        gate.end();
      }
    },
    [selectedThreadId, gate],
  );

  return { gitStatus, ctxInfo, gitBusy: gate.busy, gitAction, handleGitAction };
}
