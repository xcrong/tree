import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import Settings from "./components/Settings";
import SpawnDialog, { type SpawnConfirm } from "./components/SpawnDialog";
import WorkspaceDialog from "./components/WorkspaceDialog";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import type { Branch, DefaultsInfo, ProviderInfo, Thread } from "./types";
import {
  archiveThread,
  createBranch,
  createThread,
  deleteThread,
  setThreadProvider,
  setWorkspaces,
  spawnSubThread,
  getHealth,
  getThread,
  getDefaults,
  listBranches,
  listProviders,
  promptThread,
  switchProvider,
  toErrorMessage,
  type PromptBlock,
} from "./api/client";
import { collectSubtreeIds, loadBranchFullThreads } from "./api/threads";
import { useLiveFeed } from "./hooks/useLiveFeed";
import { forgetScroll, useScrollMemory } from "./hooks/useScrollMemory";

const OFFLINE: StatusInfo = { provider: "", model: "", backend: "后端不可达" };

// 选中持久化：刷新后回到上次浏览的 Branch/Thread，不再强制回首个。
const SEL_BRANCH_KEY = "tree.selectedBranchId";
const SEL_THREAD_KEY = "tree.selectedThreadId";

function loadStored(key: string): string {
  try {
    const v = localStorage.getItem(key);
    return typeof v === "string" ? v : "";
  } catch {
    return "";
  }
}

export default function App() {
  // branches=项目筐列表（只装 Thread ID）；threads=会话列表（含 SubThread，用 parentThreadId 区分）。
  const [branches, setBranches] = useState<Branch[]>([]);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [selectedBranchId, setSelectedBranchId] = useState(() => loadStored(SEL_BRANCH_KEY));
  const [selectedThreadId, setSelectedThreadId] = useState(() => loadStored(SEL_THREAD_KEY));
  const [online, setOnline] = useState(false);
  const [sending, setSending] = useState(false);
  const [showArchived, setShowArchived] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [defaults, setDefaults] = useState<DefaultsInfo | null>(null);
  const [status, setStatus] = useState<StatusInfo>({ ...OFFLINE, backend: "连接中…" });
  const [settingsOpen, setSettingsOpen] = useState(false);
  // 开子会话弹窗目标：null=关闭；非 null=待确认的父会话 id。
  const [spawnTarget, setSpawnTarget] = useState<string | null>(null);
  // 工作区绑定弹窗：null=关闭；bind=事后绑定某会话；create=新建防空（填完再建）。
  // create 需带 branchId（Thread 必须建在筐下）。
  const [wsDialog, setWsDialog] = useState<{ mode: "bind"; threadId: string } | { mode: "create"; branchId: string } | null>(null);
  const [wsSaving, setWsSaving] = useState(false);
  const [wsError, setWsError] = useState("");

  // 选中持久化：切选中即写 localStorage，刷新恢复（启动时快照兜底）。
  useEffect(() => {
    try {
      if (selectedBranchId) localStorage.setItem(SEL_BRANCH_KEY, selectedBranchId);
    } catch {
      // 忽略无痕/禁用存储
    }
  }, [selectedBranchId]);
  useEffect(() => {
    try {
      if (selectedThreadId) localStorage.setItem(SEL_THREAD_KEY, selectedThreadId);
    } catch {
      // 忽略无痕/禁用存储
    }
  }, [selectedThreadId]);

  // 流式增量 + SSE 订阅收敛到 useLiveFeed（rAF 节流聚合 delta，终态清增量并拉全量兜底）。
  const { liveMap, setLiveMap } = useLiveFeed({
    online,
    showArchived,
    setThreads,
    setSelectedThreadId,
    setStatus,
  });

  // 阅读位置记忆：ref 指 .scroll（唯一纵向滚动容器），按会话恢复刷新前的阅读位置。
  const scrollRef = useRef<HTMLDivElement | null>(null);
  useScrollMemory(scrollRef, selectedThreadId);

  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  // branches 只装 ID：筐内 threadIds 走 loadBranchFullThreads fan-out 拉全量（含 SubThread 二次拉取）。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [brs, ps] = await Promise.all([
          listBranches(),
          listProviders().catch((): ProviderInfo[] => []),
        ]);
        try {
          const d = await getDefaults();
          if (!cancelled) setDefaults(d);
        } catch {
          // 默认配置拉不到不阻塞启动，子会话回落走父主模型
        }
        if (cancelled) return;
        setOnline(true);
        const cur = ps.find((p) => p.current);
        setProviders(ps);
        setStatus({
          provider: cur?.id ?? "",
          model: cur?.model ?? "",
          backend: "connected（/api）",
        });
        setBranches(brs);
        // 恢复上次选中：branch/thread 均需仍存在，否则回退首个可见。
        const storedBranch = loadStored(SEL_BRANCH_KEY);
        const storedThread = loadStored(SEL_THREAD_KEY);
        const firstBranch = brs[0];
        const targetBranch = brs.find((b) => b.id === storedBranch) ?? firstBranch;
        if (!targetBranch || targetBranch.threadIds.length === 0) {
          setThreads([]);
          setSelectedBranchId(targetBranch?.id ?? "");
          setSelectedThreadId("");
          return;
        }
        setSelectedBranchId(targetBranch.id);
        const full = await loadBranchFullThreads(targetBranch);
        if (cancelled) return;
        setThreads(full);
        if (storedThread && full.some((t) => t.id === storedThread)) {
          setSelectedThreadId(storedThread);
        } else {
          const visible = full.filter((t) => t.status !== "archived");
          setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
        }
      } catch {
        if (!cancelled) {
          setOnline(false);
          setStatus({ ...OFFLINE });
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  const visibleThreads = useMemo(
    () => (showArchived ? threads : threads.filter((t) => t.status !== "archived")),
    [threads, showArchived],
  );
  const archivedCount = useMemo(
    () => threads.filter((t) => t.status === "archived").length,
    [threads],
  );

  const selected = useMemo(
    () => threads.find((t) => t.id === selectedThreadId),
    [threads, selectedThreadId],
  );
  const childrenThreads = useMemo(
    () =>
      threads.filter(
        (t) => t.parentThreadId === selectedThreadId && (showArchived || t.status !== "archived"),
      ),
    [threads, selectedThreadId, showArchived],
  );

  const isSubSelected = !!selected?.parentThreadId;
  // 底栏=主模型：主会话显示其显式（无则回落运行时 current）；子会话显示其有效（工种值或父主模型，只读禁用）。
  useEffect(() => {
    if (!selected) return;
    if (selected.parentThreadId) {
      // 子：工种值优先，否则父主模型。
      const kd = defaults?.kinds?.[selected.kind] as { provider?: string; model?: string } | undefined;
      if (kd?.provider) {
        const m = kd.model ?? "";
        setStatus((s) => (s.provider === kd.provider && s.model === m ? s : { ...s, provider: kd.provider as string, model: m }));
        return;
      }
      const parent = threads.find((x) => x.id === selected.parentThreadId);
      if (parent?.providerId) {
        const m = parent.model ?? "";
        setStatus((s) => (s.provider === parent.providerId && s.model === m ? s : { ...s, provider: parent.providerId as string, model: m }));
        return;
      }
      return;
    }
    const pid = selected.providerId;
    if (pid) {
      const m = selected.model ?? "";
      setStatus((s) => (s.provider === pid && s.model === m ? s : { ...s, provider: pid, model: m }));
      return;
    }
    const cur = providers.find((p) => p.current) ?? providers[0];
    if (cur) {
      setStatus((s) => (s.provider === cur.id && s.model === cur.model ? s : { ...s, provider: cur.id, model: cur.model }));
    }
  }, [selected?.id, selected?.providerId, selected?.model, selected?.parentThreadId, selected?.kind, providers, defaults, threads]);

  // 选 Thread：切选中 + 补拉全量（选中项可能只有旧快照，直接渲染会缺块流）。
  const handleSelectThread = useCallback((id: string) => {
    setSelectedThreadId(id);
    getThread(id)
      .then((t) => setThreads((prev) => prev.map((x) => (x.id === t.id ? t : x))))
      .catch(() => {});
  }, []);

  // 切 Branch 筐：换筐即按筐内 threadIds fan-out 拉全量并选中首个可见 Thread。
  const handleSelectBranch = useCallback(async (id: string) => {
    setSelectedBranchId(id);
    const target = branches.find((b) => b.id === id);
    // loadBranchFullThreads 内部处理空筐/空列表，返回 [] 即清空。
    const full = await loadBranchFullThreads(target);
    setThreads(full);
    const visible = full.filter((t) => t.status !== "archived");
    setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
  }, [branches]);

  // 新建主会话：主只用显式。继承选中主会话显式；无选中则用底栏现值兜底，保证新 Thread 必有显式。
  // 空标题后端回退占位，首轮成功后自动改写。
  const handleCreate = useCallback(async () => {
    if (!online) return;
    const ws = selected?.workspaces ?? [];
    let branchId = selected?.branchId ?? selectedBranchId ?? branches[0]?.id ?? "";
    if (!branchId) {
      try {
        const nb = await createBranch({});
        setBranches((prev) => [...prev, nb]);
        branchId = nb.id;
      } catch (e) {
        setStatus((s) => ({ ...s, backend: `新建失败：${toErrorMessage(e)}` }));
        return;
      }
    }
    if (ws.length === 0) {
      setWsError("");
      setWsDialog({ mode: "create", branchId });
      return;
    }
    try {
      // 子选中时新建主：用父主显式（子无模型权），无父则用底栏现值，保证必有显式。
      const parent = selected?.parentThreadId ? threads.find((x) => x.id === selected.parentThreadId) : undefined;
      const effProvider = parent?.providerId || (!selected?.parentThreadId ? selected?.providerId : undefined) || status.provider;
      const effModel = parent?.model || (!selected?.parentThreadId ? selected?.model : undefined) || status.model;
      const nt = await createThread(branchId, {
        workspaces: ws,
        ...(effProvider ? { providerId: effProvider } : {}),
        ...(effModel ? { model: effModel } : {}),
      });
      setThreads((prev) => [...prev, nt]);
      setSelectedThreadId(nt.id);
      setStatus((s) => ({ ...s, backend: "connected（/api）" }));
    } catch (e) {
      setStatus((s) => ({ ...s, backend: `新建失败：${toErrorMessage(e)}` }));
    }
  }, [online, selected, branches, selectedBranchId, threads, status]);

  // 删除已是 Sidebar 行内两步确认（arm →“确认删除？”再点才到这里），此处直接执行；
  // 级联语义：DELETE Thread 删整棵子树（子会话一并删），本地同步摘除整棵子树，SSE thread.deleted 兜底。
  const handleDelete = useCallback(
    async (id: string) => {
      try {
        await deleteThread(id);
      } catch {
        setStatus((s) => ({ ...s, backend: "删除失败：运行中稍后重试，见控制台" }));
        return;
      }
      const drop = collectSubtreeIds(threads, id);
      forgetScroll(drop);
      const next = threads.filter((t) => !drop.has(t.id));
      setThreads(next);
      if (drop.has(selectedThreadId)) {
        const vis = showArchived ? next : next.filter((t) => t.status !== "archived");
        setSelectedThreadId(vis.length > 0 ? vis[0].id : "");
      }
    },
    [threads, selectedThreadId, showArchived],
  );

  const handleArchive = useCallback(
    async (id: string, archived: boolean) => {
      try {
        await archiveThread(id, archived);
      } catch {
        setStatus((s) => ({ ...s, backend: `${archived ? "归档" : "取消归档"}失败，见控制台` }));
        return;
      }
      setThreads((prev) =>
        prev.map((t) =>
          t.id === id ? { ...t, status: archived ? ("archived" as const) : ("pending" as const) } : t,
        ),
      );
      getThread(id)
        .then((full) => setThreads((prev) => prev.map((t) => (t.id === full.id ? full : t))))
        .catch(() => {});
      if (archived && !showArchived && selectedThreadId === id) {
        const next = threads.filter((t) => t.id !== id && t.status !== "archived");
        setSelectedThreadId(next.length > 0 ? next[0].id : "");
      }
    },
    [threads, selectedThreadId, showArchived],
  );

  // 开子会话：点“+”只打开弹窗（title/task/kind），子模型走设置 Subagents，取消不发送。
  const handleSpawn = useCallback((threadId: string) => {
    setSpawnTarget(threadId);
  }, []);

  const handleSpawnConfirm = useCallback(
    async (input: SpawnConfirm) => {
      const threadId = spawnTarget;
      if (!threadId) return;
      setSpawnTarget(null);
      try {
        const res = await spawnSubThread(threadId, {
          title: input.title,
          task: input.task,
          kind: input.kind,
        });
        // 开子回包只有 {subthreadId,title,taskId}：再取全量进列表并选中。
        const full = await getThread(res.subthreadId);
        setThreads((prev) => [...prev, full]);
        setSelectedThreadId(full.id);
      } catch (e) {
        setStatus((s) => ({ ...s, backend: `新建子会话失败：${toErrorMessage(e)}` }));
      }
    },
    [spawnTarget],
  );

  const handleSpawnCancel = useCallback(() => setSpawnTarget(null), []);

  // 工作区绑定：bind=PUT 事后绑定（成功用 200 回的完整会话刷新列表项，
  // 失败展示 {error} 原文；跑中 409 直接展示，不前端预判断）；
  // create=新建防空（填完再 createThread 带上 workspaces，取消不建）。
  const handleWsCancel = useCallback(() => {
    if (wsSaving) return;
    setWsDialog(null);
    setWsError("");
  }, [wsSaving]);

  const handleWsConfirm = useCallback(
    async (path: string) => {
      if (!wsDialog) return;
      setWsSaving(true);
      setWsError("");
      try {
        if (wsDialog.mode === "bind") {
          // 跑中会话不前端预判断，后端 409 原文经 toErrorMessage 展示。
          const updated = await setWorkspaces(wsDialog.threadId, [{ path }]);
          setThreads((prev) => prev.map((t) => (t.id === updated.id ? updated : t)));
          setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          setWsDialog(null);
        } else {
          const parentWs = selected?.parentThreadId ? threads.find((x) => x.id === selected.parentThreadId) : undefined;
          const effProvider = parentWs?.providerId || (selected && !selected.parentThreadId ? selected.providerId : undefined) || status.provider;
          const effModel = parentWs?.model || (selected && !selected.parentThreadId ? selected.model : undefined) || status.model;
          const nt = await createThread(wsDialog.branchId, {
            workspaces: [{ path }],
            ...(effProvider ? { providerId: effProvider } : {}),
            ...(effModel ? { model: effModel } : {}),
          });
          setThreads((prev) => [...prev, nt]);
          setSelectedThreadId(nt.id);
          setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          setWsDialog(null);
        }
      } catch (e) {
        setWsError(toErrorMessage(e));
      } finally {
        setWsSaving(false);
      }
    },
    [wsDialog, selected, status],
  );

  // 状态栏=主模型（只改主会话显式）：子选中禁用。
  // 主：PUT /provider 改显式为唯一来源；POST /current 仅同步运行时快照做展示与老空主迁移兜底，不参与新主解析。
  const handleStatusChange = useCallback(
    async (next: StatusInfo) => {
      if (!online) {
        setStatus(next);
        return;
      }
      if (selected?.parentThreadId) {
        setStatus((s) => ({ ...s, backend: "子会话模型请在设置 Subagents 配" }));
        return;
      }
      if (next.provider === status.provider && next.model === status.model) {
        setStatus(next);
        return;
      }
      if (!next.provider) {
        setStatus(next);
        return;
      }
      try {
        const info = await switchProvider(next.provider, next.model ? next.model : undefined);
        setProviders((prev) => {
          const updated = prev.map((p) => ({ ...p, current: p.id === info.id }));
          if (!updated.some((p) => p.id === info.id)) {
            updated.push({ id: info.id, model: info.model, current: true });
          }
          return updated.map((p) => (p.id === info.id ? { ...p, model: info.model } : p));
        });
        if (selectedThreadId) {
          try {
            const updated = await setThreadProvider(selectedThreadId, info.id, info.model);
            setThreads((prev) => prev.map((t) => (t.id === updated.id ? updated : t)));
          } catch (e) {
            setStatus({ ...next, provider: info.id, model: info.model, backend: `会话模型未改：${toErrorMessage(e)}` });
            return;
          }
        }
        setStatus({ ...next, provider: info.id, model: info.model });
      } catch {
        setStatus({ ...status, backend: "切换失败，见控制台" });
      }
    },
    [online, status, selected, selectedThreadId],
  );

  const handleSend = useCallback(
    async (blocks: PromptBlock[]) => {
      if (!selected || sending || blocks.length === 0) return;
      setSending(true);
      setStatus((s) => ({ ...s, backend: "running…" }));
      // 先清掉上轮残留增量，turn_started 会再建空增量。
      setLiveMap((prev) => {
        if (!(selected.id in prev)) return prev;
        const next = { ...prev };
        delete next[selected.id];
        return next;
      });
      try {
        await promptThread(selected.id, blocks);
        const fresh = await getThread(selected.id);
        setThreads((prev) => prev.map((t) => (t.id === fresh.id ? fresh : t)));
      } catch (e) {
        // 失败不吞错，状态栏提示；绑定问题改一句话引导先绑定。
        const msg = toErrorMessage(e);
        setStatus((s) => ({ ...s, backend: msg.includes("绑定") ? "先绑定工作区再发送" : "prompt 失败，见控制台" }));
      } finally {
        setSending(false);
      }
    },
    [selected, sending, setLiveMap],
  );

  const live = selectedThreadId ? (liveMap[selectedThreadId] ?? { text: "", thinking: "", summary: "", tool: "" }) : { text: "", thinking: "", summary: "", tool: "" };

  // 实时摘要复用历史渲染：把累积摘要拼成 reasoning_summary 块追加到展示用会话，
  // 不写回 threads（落盘后全量刷新自然接管，tool.started/终态清增量防叠影）。
  const displayThread = useMemo(() => {
    if (!selected || !live.summary) return selected;
    return {
      ...selected,
      messages: [
        ...(selected.messages ?? []),
        {
          Role: "assistant" as const,
          Blocks: [
            { Kind: "reasoning_summary" as const, Text: live.summary, ToolID: "", Name: "", Args: "", IsErr: false },
          ],
        },
      ],
    };
  }, [selected, live.summary]);

  return (
    <div className="app">
      <Sidebar
        branches={branches}
        threads={visibleThreads}
        allThreads={threads}
        selectedBranchId={selectedBranchId || selected?.branchId || branches[0]?.id || ""}
        selectedThreadId={selectedThreadId}
        onSelectBranch={(id) => void handleSelectBranch(id)}
        onSelectThread={handleSelectThread}
        onCreate={() => void handleCreate()}
        onDelete={(id) => void handleDelete(id)}
        onArchive={(id, archived) => void handleArchive(id, archived)}
        onSpawn={handleSpawn}
        showArchived={showArchived}
        onToggleArchived={() => setShowArchived((v) => !v)}
        archivedCount={archivedCount}
      />
      <main className="main">
        <div className="scroll" ref={scrollRef}>
          {selected && (
            <div className="set-row" style={{ marginBottom: 8, alignItems: "flex-start" }}>
              <span className="set-meta">工作区：</span>
              {(selected.workspaces ?? []).length > 0 ? (
                <div style={{ flex: 1, minWidth: 0 }}>
                  {(selected.workspaces ?? []).map((w, i) => (
                    <div key={i} className="set-mono" style={{ fontSize: 12, wordBreak: "break-all" }}>
                      {w.Path || "(空)"}
                    </div>
                  ))}
                </div>
              ) : (
                <span className="set-error">未绑定</span>
              )}
              <button
                className="btn-ghost"
                onClick={() => {
                  setWsError("");
                  setWsDialog({ mode: "bind", threadId: selected.id });
                }}
                title="绑定工作区目录"
              >
                绑定目录
              </button>
            </div>
          )}
          <BlockStream
            thread={displayThread}
            childSubThreads={childrenThreads}
            onOpenThread={handleSelectThread}
            onSend={(blocks) => void handleSend(blocks)}
            sending={sending}
            liveText={live.text}
            liveThinking={live.thinking}
            liveTool={live.tool}
          />
        </div>
      </main>
      <StatusBar status={status} usage={selected?.usage ?? null} onChange={(next) => void handleStatusChange(next)} providers={providers} onOpenSettings={() => setSettingsOpen(true)} disabled={isSubSelected} disabledHint="子会话模型请在设置 Subagents 配，底栏只改主会话" />
      {settingsOpen && (
        <div className="dialog-mask" onClick={() => setSettingsOpen(false)}>
          <div
            className="dialog settings-dialog"
            role="dialog"
            aria-label="设置"
            onClick={(e) => e.stopPropagation()}
          >
            <Settings online={online} providers={providers} onProvidersChange={setProviders} onClose={() => {
            setSettingsOpen(false);
            getDefaults().then((d) => setDefaults(d)).catch(() => {});
          }} />
          </div>
        </div>
      )}
      {spawnTarget !== null &&
        (() => {
          const target = threads.find((t) => t.id === spawnTarget);
          return (
            <SpawnDialog
              threadId={spawnTarget}
              threadTitle={target?.title || spawnTarget}
              onConfirm={(input) => void handleSpawnConfirm(input)}
              onCancel={handleSpawnCancel}
            />
          );
        })()}
      {wsDialog !== null &&
        (() => {
          const initial =
            wsDialog.mode === "bind"
              ? (threads.find((t) => t.id === wsDialog.threadId)?.workspaces ?? [])[0]?.Path ?? ""
              : "";
          return (
            <WorkspaceDialog
              initialPath={initial}
              saving={wsSaving}
              error={wsError}
              confirmLabel={wsDialog.mode === "bind" ? "保存" : "新建"}
              onConfirm={(p) => void handleWsConfirm(p)}
              onCancel={handleWsCancel}
            />
          );
        })()}
    </div>
  );
}
