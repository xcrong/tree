import { useCallback, useEffect, useMemo, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import Settings from "./components/Settings";
import SpawnDialog, { type SpawnConfirm } from "./components/SpawnDialog";
import WorkspaceDialog from "./components/WorkspaceDialog";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import type { Branch, ProviderInfo } from "./types";
import {
  archiveBranch,
  createBranch,
  deleteBranch,
  setWorkspaces,
  spawnBranch,
  getBranch,
  getHealth,
  listBranches,
  listProviders,
  promptBranch,
  subscribeEvents,
  switchProvider,
  toErrorMessage,
} from "./api/client";

const OFFLINE: StatusInfo = { provider: "", model: "", usage: "—", backend: "后端不可达" };

export default function App() {
  const [branches, setBranches] = useState<Branch[]>([]);
  const [selectedId, setSelectedId] = useState("");
  const [online, setOnline] = useState(false);
  const [sending, setSending] = useState(false);
  const [showArchived, setShowArchived] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [status, setStatus] = useState<StatusInfo>({ ...OFFLINE, backend: "连接中…" });
  const [settingsOpen, setSettingsOpen] = useState(false);
  // 开子分支弹窗目标：null=关闭；非 null=待确认的父分支 id。
  const [spawnTarget, setSpawnTarget] = useState<string | null>(null);
  // 工作区绑定弹窗：null=关闭；bind=事后绑定某分支；create=新建防空（填完再建）。
  const [wsDialog, setWsDialog] = useState<{ mode: "bind"; branchId: string } | { mode: "create" } | null>(null);
  const [wsSaving, setWsSaving] = useState(false);
  const [wsError, setWsError] = useState("");
  // 流式增量：task.updated 的 text/reasoning/reasoning_summary/tool 增量按 branchId 累积，
  // 完成/失败/中断时清掉并以全量兜底（后端只在完成时落盘，增量期 getBranch 无新内容）。
  const [liveMap, setLiveMap] = useState<
    Record<string, { text: string; thinking: string; summary: string; tool: string }>
  >({});

  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [list, ps] = await Promise.all([
          listBranches(),
          listProviders().catch((): ProviderInfo[] => []),
        ]);
        if (cancelled) return;
        setOnline(true);
        const cur = ps.find((p) => p.current);
        setProviders(ps);
        setStatus({
          provider: cur?.id ?? "",
          model: cur?.model ?? "",
          usage: "—",
          backend: "connected（/api）",
        });
        setBranches(list);
        const visible = list.filter((b) => b.status !== "archived");
        const firstId = (visible.length > 0 ? visible[0] : list[0])?.id ?? "";
        setSelectedId(firstId);
        if (firstId) {
          // 列表是摘要（无 messages），选中项补拉全量才有块流。
          getBranch(firstId)
            .then((full) => {
              if (!cancelled) setBranches((prev) => prev.map((b) => (b.id === full.id ? full : b)));
            })
            .catch(() => {});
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

  // SSE：live 才订阅增量事件。
  // created/deleted/archived 走结构化更新（免全量拉）；turn/tool 等走单分支刷新；
  // 刷新 404（删后竞态）时摘除本地项，选中被删则清空选中由空态承接。
  // 流式：turn.started 建空增量并拉一次（拿 user 消息 + running）；
  // task.updated 只拼 liveMap 不拉全量（后端增量期落盘无新内容，逐 delta 拉全量既浪费又无显示）；
  // tool.finished 拉一次（toolresult 已落盘）；completed/failed/interrupted 清增量并拉全量兜底。
  useEffect(() => {
    if (!online) return;
    const refreshOne = (id: string) => {
      getBranch(id)
        .then((b) =>
          setBranches((prev) =>
            prev.some((x) => x.id === b.id)
              ? prev.map((x) => (x.id === b.id ? b : x))
              : [...prev, b],
          ),
        )
        .catch(() => {
          // 删后竞态：全量拉取已无此分支，本地摘除。
          setBranches((prev) => prev.filter((x) => x.id !== id));
          setSelectedId((prev) => (prev === id ? "" : prev));
        });
    };
    const off = subscribeEvents(
      (ev) => {
        if (!ev.branchId) return;
        const t = ev.type;
        if (t === "branch.deleted") {
          const deletedId = ev.branchId;
          setBranches((prev) => prev.filter((x) => x.id !== deletedId));
          setSelectedId((prev) => (prev === deletedId ? "" : prev));
          setLiveMap((prev) => {
            if (!(deletedId in prev)) return prev;
            const next = { ...prev };
            delete next[deletedId];
            return next;
          });
          return;
        }
        if (t === "branch.created") {
          getBranch(ev.branchId)
            .then((b) =>
              setBranches((prev) =>
                prev.some((x) => x.id === b.id)
                  ? prev.map((x) => (x.id === b.id ? b : x))
                  : [...prev, b],
              ),
            )
            .catch(() => {});
          return;
        }
        if (t === "turn.started") {
          setLiveMap((prev) => ({ ...prev, [ev.branchId]: { text: "", thinking: "", summary: "", tool: "" } }));
          setStatus((s) => ({ ...s, backend: "running…" }));
          refreshOne(ev.branchId);
          return;
        }
        if (t === "task.updated") {
          const p = ev.payload as any;
          if (typeof p === "string") {
            // 后端重试提示（attempt N 重试）：只进状态栏，不刷分支。
            if (p.trim() !== "") setStatus((s) => ({ ...s, backend: p }));
            return;
          }
          if (p && typeof p === "object") {
            const kind = (p.Type ?? p.type ?? "") as string;
            if (kind === "text_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) {
                setLiveMap((prev) => {
                  const cur = prev[ev.branchId] ?? { text: "", thinking: "", summary: "", tool: "" };
                  return { ...prev, [ev.branchId]: { ...cur, text: cur.text + d } };
                });
              }
              return;
            }
            if (kind === "reasoning_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) {
                setLiveMap((prev) => {
                  const cur = prev[ev.branchId] ?? { text: "", thinking: "", summary: "", tool: "" };
                  return { ...prev, [ev.branchId]: { ...cur, thinking: cur.thinking + d } };
                });
              }
              return;
            }
            if (kind === "reasoning_summary_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) {
                setLiveMap((prev) => {
                  const cur = prev[ev.branchId] ?? { text: "", thinking: "", summary: "", tool: "" };
                  return { ...prev, [ev.branchId]: { ...cur, summary: cur.summary + d } };
                });
              }
              return;
            }
            if (kind === "tool_args_delta") {
              const d = (p.ToolArgsDelta ?? p.toolArgsDelta ?? p.args ?? "") as string;
              if (d) {
                setLiveMap((prev) => {
                  const cur = prev[ev.branchId] ?? { text: "", thinking: "", summary: "", tool: "" };
                  return { ...prev, [ev.branchId]: { ...cur, tool: cur.tool + d } };
                });
              }
              return;
            }
            if (kind === "usage") {
              const u = (p.Usage ?? p.usage ?? {}) as any;
              const inp = u.InputTokens ?? u.inputTokens ?? u.input_tokens;
              const out = u.OutputTokens ?? u.outputTokens ?? u.output_tokens;
              if (typeof inp === "number" || typeof out === "number") {
                setStatus((s) => ({ ...s, usage: `in ${inp ?? "—"} / out ${out ?? "—"}` }));
              }
              return;
            }
            if (kind === "done") return;
          }
          // 未知 task.updated 载荷：不拉全量，避免逐 delta 轰后端。
          return;
        }
        if (t === "tool.started") {
          const name = (ev.payload as any)?.toString?.() ?? "";
          if (name) setStatus((s) => ({ ...s, backend: `tool: ${name}` }));
          // 本轮 assistant 已落盘（appendAssistant 在 tool.started 之前），
          // 清掉 live 避免“已持久化 + 还在 live 里”叠影；下一轮 delta 从空开始拼。
          setLiveMap((prev) => {
            if (!(ev.branchId in prev)) return prev;
            const next = { ...prev };
            next[ev.branchId] = { text: "", thinking: "", summary: "", tool: "" };
            return next;
          });
          return;
        }
        if (t === "tool.finished") {
          refreshOne(ev.branchId);
          return;
        }
        if (t === "branch.completed" || t === "branch.failed" || t === "branch.interrupted") {
          setLiveMap((prev) => {
            if (!(ev.branchId in prev)) return prev;
            const next = { ...prev };
            delete next[ev.branchId];
            return next;
          });
          if (t === "branch.completed") setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          else if (t === "branch.failed") setStatus((s) => ({ ...s, backend: "failed，见日志" }));
          else setStatus((s) => ({ ...s, backend: "cancelled" }));
          refreshOne(ev.branchId);
          return;
        }
        refreshOne(ev.branchId);
      },
      () => {},
    );
    return off;
  }, [online]);

  const visibleBranches = useMemo(
    () => (showArchived ? branches : branches.filter((b) => b.status !== "archived")),
    [branches, showArchived],
  );
  const archivedCount = useMemo(
    () => branches.filter((b) => b.status === "archived").length,
    [branches],
  );

  const selected = useMemo(
    () => branches.find((b) => b.id === selectedId),
    [branches, selectedId],
  );
  const childrenBranches = useMemo(
    () =>
      branches.filter(
        (b) => b.parentId === selectedId && (showArchived || b.status !== "archived"),
      ),
    [branches, selectedId, showArchived],
  );

  // 选分支：切选中 + 补拉全量（列表摘要无 messages，直接渲染会空流）。
  const handleSelect = useCallback((id: string) => {
    setSelectedId(id);
    getBranch(id)
      .then((b) => setBranches((prev) => prev.map((x) => (x.id === b.id ? b : x))))
      .catch(() => {});
  }, []);

  const handleCreate = useCallback(async () => {
    if (!online) return;
    // 新建不弹标题框：默认 NewThread，首轮成功后后端按首条 user 消息自动改写，
    // branch.completed 全量刷新后侧栏/标题自动更新。
    // 继承当前选中分支的 providerId/model（如无则不传，后端按 kind/全局回落）。
    // 新建防空：无可继承 workspaces（未选中或选中为空）时先弹绑定弹窗，填完再建；取消不建。
    const ws = selected?.workspaces ?? [];
    if (ws.length === 0) {
      setWsError("");
      setWsDialog({ mode: "create" });
      return;
    }
    try {
      const nb = await createBranch({
        goal: "NewThread",
        workspaces: ws,
        ...(selected?.providerId ? { providerId: selected.providerId } : {}),
        ...(selected?.model ? { model: selected.model } : {}),
      });
      setBranches((prev) => [...prev, nb]);
      setSelectedId(nb.id);
      setStatus((s) => ({ ...s, backend: "connected（/api）" }));
    } catch (e) {
      setStatus((s) => ({ ...s, backend: `新建失败：${toErrorMessage(e)}` }));
    }
  }, [online, selected]);

  const handleDelete = useCallback(
    async (id: string) => {
      const target = branches.find((b) => b.id === id);
      if (!window.confirm(`删除会话“${target?.goal || id}”？\n子分支保留，父引用摘除，磁盘文件清掉。`)) return;
      try {
        await deleteBranch(id);
      } catch {
        setStatus((s) => ({ ...s, backend: "删除失败：运行中稍后重试，见控制台" }));
        return;
      }
      const next = branches.filter((b) => b.id !== id);
      setBranches(next);
      if (selectedId === id) {
        const vis = showArchived ? next : next.filter((b) => b.status !== "archived");
        setSelectedId(vis.length > 0 ? vis[0].id : "");
      }
    },
    [branches, selectedId, showArchived],
  );

  const handleArchive = useCallback(
    async (id: string, archived: boolean) => {
      try {
        await archiveBranch(id, archived);
      } catch {
        setStatus((s) => ({ ...s, backend: `${archived ? "归档" : "取消归档"}失败，见控制台` }));
        return;
      }
      setBranches((prev) =>
        prev.map((b) =>
          b.id === id ? { ...b, status: archived ? ("archived" as const) : ("pending" as const) } : b,
        ),
      );
      getBranch(id)
        .then((full) => setBranches((prev) => prev.map((b) => (b.id === full.id ? full : b))))
        .catch(() => {});
      if (archived && !showArchived && selectedId === id) {
        const next = branches.filter((b) => b.id !== id && b.status !== "archived");
        setSelectedId(next.length > 0 ? next[0].id : "");
      }
    },
    [branches, selectedId, showArchived],
  );

  // 开子分支：点“+”只打开弹窗（name/task/kind/provider/model），
  // 确认后透传 providerId/model，取消不发送。
  const handleSpawn = useCallback((parentId: string) => {
    setSpawnTarget(parentId);
  }, []);

  const handleSpawnConfirm = useCallback(
    async (input: SpawnConfirm) => {
      const parentId = spawnTarget;
      if (!parentId) return;
      setSpawnTarget(null);
      try {
        const nb = await spawnBranch(parentId, {
          name: input.name,
          task: input.task,
          kind: input.kind,
          ...(input.providerId ? { providerId: input.providerId } : {}),
          ...(input.model ? { model: input.model } : {}),
        });
        setBranches((prev) => [...prev, nb]);
        setSelectedId(nb.id);
      } catch (e) {
        setStatus((s) => ({ ...s, backend: `新建子会话失败：${toErrorMessage(e)}` }));
      }
    },
    [spawnTarget],
  );

  const handleSpawnCancel = useCallback(() => setSpawnTarget(null), []);

  // 工作区绑定：bind=PUT 事后绑定（成功用 200 回的完整分支刷新列表项，
  // 失败展示 {error} 原文；跑中 409 直接展示，不前端预判断）；
  // create=新建防空（填完再 createBranch 带上 workspaces，取消不建）。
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
          // 跑中分支不前端预判断，后端 409 原文经 toErrorMessage 展示。
          const updated = await setWorkspaces(wsDialog.branchId, [{ path }]);
          setBranches((prev) => prev.map((b) => (b.id === updated.id ? updated : b)));
          setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          setWsDialog(null);
        } else {
          const nb = await createBranch({
            goal: "NewThread",
            workspaces: [{ path }],
            ...(selected?.providerId ? { providerId: selected.providerId } : {}),
            ...(selected?.model ? { model: selected.model } : {}),
          });
          setBranches((prev) => [...prev, nb]);
          setSelectedId(nb.id);
          setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          setWsDialog(null);
        }
      } catch (e) {
        setWsError(toErrorMessage(e));
      } finally {
        setWsSaving(false);
      }
    },
    [wsDialog, selected],
  );

  // 状态栏变更：live 下 provider/model 切换都走后端
  // POST /api/providers/current（model 为空守后端配置值）；
  // 离线时纯本地。切换失败回滚选择并提示。
  const handleStatusChange = useCallback(
    async (next: StatusInfo) => {
      if (!online) {
        setStatus(next);
        return;
      }
      if (next.provider !== status.provider) {
        try {
          const info = await switchProvider(next.provider);
          setProviders((prev) => {
            const updated = prev.map((p) => ({ ...p, current: p.id === info.id }));
            if (!updated.some((p) => p.id === info.id)) {
              updated.push({ id: info.id, model: info.model, current: true });
            }
            return updated.map((p) =>
              p.id === info.id ? { ...p, model: info.model } : p,
            );
          });
          setStatus({ ...next, provider: info.id, model: info.model });
        } catch {
          setStatus({ ...status, backend: "切换失败，见控制台" });
        }
        return;
      }
      if (next.model !== status.model) {
        try {
          const info = await switchProvider(status.provider, next.model);
          setProviders((prev) =>
            prev.map((p) => (p.id === info.id ? { ...p, model: info.model } : p)),
          );
          setStatus({ ...next, provider: info.id, model: info.model });
        } catch {
          setStatus({ ...status, backend: "切换失败，见控制台" });
        }
        return;
      }
      setStatus(next);
    },
    [online, status],
  );

  const handleSend = useCallback(
    async (text: string) => {
      if (!selected || selected.depth === 0 || sending) return;
      setSending(true);
      setStatus((s) => ({ ...s, backend: "running…" }));
      // 先清掉上轮残留增量，turn.started 会再建空增量。
      setLiveMap((prev) => {
        if (!(selected.id in prev)) return prev;
        const next = { ...prev };
        delete next[selected.id];
        return next;
      });
      try {
        await promptBranch(selected.id, text);
        const fresh = await getBranch(selected.id);
        setBranches((prev) => prev.map((b) => (b.id === fresh.id ? fresh : b)));
      } catch (e) {
        // 失败不吞错，状态栏提示；绑定问题改一句话引导先绑定。
        const msg = toErrorMessage(e);
        setStatus((s) => ({ ...s, backend: msg.includes("绑定") ? "先绑定工作区再发送" : "prompt 失败，见控制台" }));
      } finally {
        setSending(false);
      }
    },
    [selected, sending],
  );

  const live = selectedId ? (liveMap[selectedId] ?? { text: "", thinking: "", summary: "", tool: "" }) : { text: "", thinking: "", summary: "", tool: "" };

  // 实时摘要复用历史渲染：把累积摘要拼成 reasoning_summary 块追加到展示用分支，
  // 不写回 branches（落盘后全量刷新自然接管，tool.started/终态清增量防叠影）。
  const displayBranch = useMemo(() => {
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
        branches={visibleBranches}
        selectedId={selectedId}
        onSelect={handleSelect}
        onCreate={handleCreate}
        onDelete={handleDelete}
        onArchive={handleArchive}
        onSpawn={handleSpawn}
        showArchived={showArchived}
        onToggleArchived={() => setShowArchived((v) => !v)}
        archivedCount={archivedCount}
      />
      <main className="main">
        <div className="scroll">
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
                  setWsDialog({ mode: "bind", branchId: selected.id });
                }}
                title="绑定工作区目录"
              >
                绑定目录
              </button>
            </div>
          )}
          <BlockStream
            branch={displayBranch}
            childrenBranches={childrenBranches}
            onOpenBranch={handleSelect}
            onSend={handleSend}
            sending={sending}
            liveText={live.text}
            liveThinking={live.thinking}
            liveTool={live.tool}
          />
        </div>
      </main>
      <StatusBar
        status={status}
        onChange={handleStatusChange}
        providers={providers}
        onOpenSettings={() => setSettingsOpen(true)}
      />
      {settingsOpen && (
        <div className="dialog-mask" onClick={() => setSettingsOpen(false)}>
          <div
            className="dialog settings-dialog"
            role="dialog"
            aria-label="设置"
            onClick={(e) => e.stopPropagation()}
          >
            <Settings
              online={online}
              providers={providers}
              onProvidersChange={setProviders}
              onClose={() => setSettingsOpen(false)}
            />
          </div>
        </div>
      )}
      {spawnTarget !== null &&
        (() => {
          const target = branches.find((b) => b.id === spawnTarget);
          return (
            <SpawnDialog
              parentId={spawnTarget}
              parentGoal={target?.goal || spawnTarget}
              defaultProviderId={target?.providerId}
              defaultModel={target?.model}
              providers={providers}
              onConfirm={handleSpawnConfirm}
              onCancel={handleSpawnCancel}
            />
          );
        })()}
      {wsDialog !== null &&
        (() => {
          const initial =
            wsDialog.mode === "bind"
              ? (branches.find((b) => b.id === wsDialog.branchId)?.workspaces ?? [])[0]?.Path ?? ""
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
