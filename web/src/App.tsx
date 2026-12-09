import { useCallback, useEffect, useMemo, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import Settings from "./components/Settings";
import SpawnDialog, { type SpawnConfirm } from "./components/SpawnDialog";
import WorkspaceDialog from "./components/WorkspaceDialog";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import type { Branch, ProviderInfo, Thread } from "./types";
import {
  archiveThread,
  createBranch,
  createThread,
  deleteThread,
  setWorkspaces,
  spawnSubThread,
  getHealth,
  getThread,
  listBranches,
  listProviders,
  promptThread,
  subscribeEvents,
  switchProvider,
  toErrorMessage,
} from "./api/client";

const OFFLINE: StatusInfo = { provider: "", model: "", usage: "—", backend: "后端不可达" };

// 新建会话默认标题（T6 名词英文，带空格；首轮成功后后端按首条 user 消息自动改写）。
const NEW_THREAD_TITLE = "New Thread";

export default function App() {
  // branches=项目筐列表（只装 Thread ID）；threads=会话列表（含 SubThread，用 parentThreadId 区分）。
  const [branches, setBranches] = useState<Branch[]>([]);
  const [threads, setThreads] = useState<Thread[]>([]);
  const [selectedBranchId, setSelectedBranchId] = useState("");
  const [selectedThreadId, setSelectedThreadId] = useState("");
  const [online, setOnline] = useState(false);
  const [sending, setSending] = useState(false);
  const [showArchived, setShowArchived] = useState(false);
  const [providers, setProviders] = useState<ProviderInfo[]>([]);
  const [status, setStatus] = useState<StatusInfo>({ ...OFFLINE, backend: "连接中…" });
  const [settingsOpen, setSettingsOpen] = useState(false);
  // 开子会话弹窗目标：null=关闭；非 null=待确认的父会话 id。
  const [spawnTarget, setSpawnTarget] = useState<string | null>(null);
  // 工作区绑定弹窗：null=关闭；bind=事后绑定某会话；create=新建防空（填完再建）。
  // create 需带 branchId（Thread 必须建在筐下）。
  const [wsDialog, setWsDialog] = useState<{ mode: "bind"; threadId: string } | { mode: "create"; branchId: string } | null>(null);
  const [wsSaving, setWsSaving] = useState(false);
  const [wsError, setWsError] = useState("");
  // 流式增量：task.updated 的 text/reasoning/reasoning_summary/tool 增量按 threadId 累积，
  // 完成/失败/中断时清掉并以全量兜底（后端只在完成时落盘，增量期 getThread 无新内容）。
  const [liveMap, setLiveMap] = useState<
    Record<string, { text: string; thinking: string; summary: string; tool: string }>
  >({});

  // 启动探活：health 通即 live（空列表也是 live，走空态）；
  // 不通只显示离线空态，不编任何假数据。
  // branches 只装 ID：逐个取筐内 threadIds 并 fan-out 拉全量（GET /api/threads/{id} 即全量，无需二次补拉）。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const [brs, ps] = await Promise.all([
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
        setBranches(brs);
        const firstBranch = brs[0];
        if (!firstBranch || firstBranch.threadIds.length === 0) {
          setThreads([]);
          setSelectedBranchId(firstBranch?.id ?? "");
          setSelectedThreadId("");
          return;
        }
        setSelectedBranchId(firstBranch.id);
        const settled = await Promise.all(
          firstBranch.threadIds.map((id) => getThread(id).catch(() => null)),
        );
        if (cancelled) return;
        const mains = settled.filter((t): t is Thread => t !== null);
        // 子会话不在 Branch.threadIds 里（只在 parent.children 里），刷新必须二次 fan-out 拉子会话，否则刷新即丢。
        const childIds = [...new Set(mains.flatMap((t) => t.children ?? []))].filter(
          (id) => !mains.some((m) => m.id === id),
        );
        const settledSubs = childIds.length
          ? await Promise.all(childIds.map((id) => getThread(id).catch(() => null)))
          : [];
        if (cancelled) return;
        const full = [...mains, ...settledSubs.filter((t): t is Thread => t !== null)];
        setThreads(full);
        const visible = full.filter((t) => t.status !== "archived");
        setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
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

  // SSE：live 才订阅增量事件（统一 thread.*，按 threadId 映射到新 state）。
  // created/deleted/archived 走结构化更新（免全量拉）；turn/tool 等走单会话刷新；
  // 刷新 404（删后竞态）时摘除本地项，选中被删则清空选中由空态承接。
  // 流式：turn_started 建空增量并拉一次（拿 user 消息 + running）；
  // task.updated 只拼 liveMap 不拉全量（后端增量期落盘无新内容，逐 delta 拉全量既浪费又无显示）；
  // tool.finished 拉一次（toolresult 已落盘）；completed/failed/interrupted 清增量并拉全量兜底。
  useEffect(() => {
    if (!online) return;
    // 流式 delta 聚合：SSE 10-30/s，直接每条 setState 会整棵 App 重渲染。
    // 主流做法（Vercel streamdown 同理）：原始串攒在局部 pending，rAF 一帧 flush 一次 setLiveMap，
    // 把 50-100evt/s 合成 60fps，肉眼无差、React 压力降一个数量级。
    // 结构性事件（turn_started/tool_started/终态/删除）直接改 liveMap 并丢弃该会话 pending，防旧增量在清空后又冒出来。
    type LiveBuf = { text: string; thinking: string; summary: string; tool: string };
    const pending: Record<string, LiveBuf> = {};
    let raf = 0;
    const flushPending = () => {
      raf = 0;
      const keys = Object.keys(pending);
      if (keys.length === 0) return;
      const snap: Record<string, LiveBuf> = {};
      for (const k of keys) {
        snap[k] = pending[k];
        delete pending[k];
      }
      setLiveMap((prev) => {
        let changed = false;
        const next = { ...prev };
        for (const [tid, d] of Object.entries(snap)) {
          if (!d.text && !d.thinking && !d.summary && !d.tool) continue;
          const cur = next[tid] ?? { text: "", thinking: "", summary: "", tool: "" };
          next[tid] = {
            text: cur.text + d.text,
            thinking: cur.thinking + d.thinking,
            summary: cur.summary + d.summary,
            tool: cur.tool + d.tool,
          };
          changed = true;
        }
        return changed ? next : prev;
      });
    };
    const queueDelta = (tid: string, field: keyof LiveBuf, d: string) => {
      if (!d) return;
      const cur = pending[tid] ?? { text: "", thinking: "", summary: "", tool: "" };
      cur[field] += d;
      pending[tid] = cur;
      if (!raf) raf = requestAnimationFrame(flushPending);
    };
    const dropPending = (tid: string) => {
      delete pending[tid];
    };
    const refreshOne = (id: string) => {
      getThread(id)
        .then((t) =>
          setThreads((prev) =>
            prev.some((x) => x.id === t.id)
              ? prev.map((x) => (x.id === t.id ? t : x))
              : [...prev, t],
          ),
        )
        .catch(() => {
          // 删后竞态：全量拉取已无此会话，本地摘除。
          setThreads((prev) => prev.filter((x) => x.id !== id));
          setSelectedThreadId((prev) => (prev === id ? "" : prev));
        });
    };
    // 本地级联摘除：删 Thread 时其子会话一并摘除（后端同样级联删并逐条发 thread.deleted，SSE 兜底）。
    const removeSubtree = (id: string) => {
      dropPending(id);
      setThreads((prev) => {
        const drop = new Set<string>([id]);
        let grown = true;
        while (grown) {
          grown = false;
          for (const t of prev) {
            if (t.parentThreadId && drop.has(t.parentThreadId) && !drop.has(t.id)) {
              drop.add(t.id);
              grown = true;
            }
          }
        }
        return prev.filter((t) => !drop.has(t.id));
      });
      setSelectedThreadId((prev) => {
        if (prev === "") return prev;
        return prev === id ? "" : prev;
      });
      setLiveMap((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
    };
    const off = subscribeEvents(
      (ev) => {
        if (!ev.threadId) return;
        const t = ev.type;
        if (t === "thread.deleted") {
          removeSubtree(ev.threadId);
          return;
        }
        if (t === "thread.created") {
          getThread(ev.threadId)
            .then((th) =>
              setThreads((prev) =>
                prev.some((x) => x.id === th.id)
                  ? prev.map((x) => (x.id === th.id ? th : x))
                  : [...prev, th],
              ),
            )
            .catch(() => {});
          return;
        }
        if (t === "thread.archived") {
          const p = ev.payload;
          if (typeof p === "boolean") {
            const archived = p;
            setThreads((prev) =>
              prev.map((x) =>
                x.id === ev.threadId
                  ? { ...x, status: archived ? ("archived" as const) : ("pending" as const) }
                  : x,
              ),
            );
            if (archived && !showArchived) {
              setSelectedThreadId((prev) => (prev === ev.threadId ? "" : prev));
            }
          }
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.turn_started") {
          dropPending(ev.threadId);
          setLiveMap((prev) => ({ ...prev, [ev.threadId]: { text: "", thinking: "", summary: "", tool: "" } }));
          setStatus((s) => ({ ...s, backend: "running…" }));
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.task_updated") {
          const p = ev.payload as any;
          if (typeof p === "string") {
            // 后端重试提示（attempt N 重试）：只进状态栏，不刷会话。
            if (p.trim() !== "") setStatus((s) => ({ ...s, backend: p }));
            return;
          }
          if (p && typeof p === "object") {
            const kind = (p.Type ?? p.type ?? "") as string;
            if (kind === "text_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) queueDelta(ev.threadId, "text", d);
              return;
            }
            if (kind === "reasoning_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) queueDelta(ev.threadId, "thinking", d);
              return;
            }
            if (kind === "reasoning_summary_delta") {
              const d = (p.Text ?? p.text ?? "") as string;
              if (d) queueDelta(ev.threadId, "summary", d);
              return;
            }
            if (kind === "tool_args_delta") {
              const d = (p.ToolArgsDelta ?? p.toolArgsDelta ?? p.args ?? "") as string;
              if (d) queueDelta(ev.threadId, "tool", d);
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
        if (t === "thread.tool_started") {
          const name = (ev.payload as any)?.toString?.() ?? "";
          if (name) setStatus((s) => ({ ...s, backend: `tool: ${name}` }));
          // 本轮 assistant 已落盘（appendAssistant 在 tool_started 之前），
          // 清掉 live 避免“已持久化 + 还在 live 里”叠影；下一轮 delta 从空开始拼。
          dropPending(ev.threadId);
          setLiveMap((prev) => {
            if (!(ev.threadId in prev)) return prev;
            const next = { ...prev };
            next[ev.threadId] = { text: "", thinking: "", summary: "", tool: "" };
            return next;
          });
          return;
        }
        if (t === "thread.tool_finished") {
          refreshOne(ev.threadId);
          return;
        }
        if (t === "thread.completed" || t === "thread.failed" || t === "thread.interrupted") {
          dropPending(ev.threadId);
          setLiveMap((prev) => {
            if (!(ev.threadId in prev)) return prev;
            const next = { ...prev };
            delete next[ev.threadId];
            return next;
          });
          if (t === "thread.completed") setStatus((s) => ({ ...s, backend: "connected（/api）" }));
          else if (t === "thread.failed") setStatus((s) => ({ ...s, backend: "failed，见日志" }));
          else setStatus((s) => ({ ...s, backend: "cancelled" }));
          refreshOne(ev.threadId);
          return;
        }
        refreshOne(ev.threadId);
      },
      () => {},
    );
    return () => {
      if (raf) cancelAnimationFrame(raf);
      off();
    };
  }, [online, showArchived]);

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

  // 选 Thread：切选中 + 补拉全量（选中项可能只有旧快照，直接渲染会缺块流）。
  const handleSelectThread = useCallback((id: string) => {
    setSelectedThreadId(id);
    getThread(id)
      .then((t) => setThreads((prev) => prev.map((x) => (x.id === t.id ? t : x))))
      .catch(() => {});
  }, []);

  // 切 Branch 筐：换筐即按筐内 threadIds fan-out 拉全量并选中首个可见 Thread。
  // 子会话同样二次 fan-out（只在 parent.children 里），否则切筐/刷新即丢子会话。
  const handleSelectBranch = useCallback(async (id: string) => {
    setSelectedBranchId(id);
    const target = branches.find((b) => b.id === id);
    if (!target || target.threadIds.length === 0) {
      setThreads([]);
      setSelectedThreadId("");
      return;
    }
    const settled = await Promise.all(target.threadIds.map((tid) => getThread(tid).catch(() => null)));
    const mains = settled.filter((t): t is Thread => t !== null);
    const childIds = [...new Set(mains.flatMap((t) => t.children ?? []))].filter(
      (cid) => !mains.some((m) => m.id === cid),
    );
    const settledSubs = childIds.length
      ? await Promise.all(childIds.map((tid) => getThread(tid).catch(() => null)))
      : [];
    const full = [...mains, ...settledSubs.filter((t): t is Thread => t !== null)];
    setThreads(full);
    const visible = full.filter((t) => t.status !== "archived");
    setSelectedThreadId((visible.length > 0 ? visible[0] : full[0])?.id ?? "");
  }, [branches]);

  // 新建会话走新路由：先定筐（选中会话所在筐，无选中用首筐，无筐先建筐），
  // 再 POST /api/branches/{branchId}/threads。默认 New Thread，
  // 首轮成功后后端按首条 user 消息自动改写，thread.completed 全量刷新后侧栏/标题自动更新。
  // 继承当前选中会话的 providerId/model（如无则不传，后端按工种/全局回落）。
  // 新建防空：无可继承 workspaces（未选中或选中为空）时先弹绑定弹窗，填完再建；取消不建。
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
      const nt = await createThread(branchId, {
        title: NEW_THREAD_TITLE,
        workspaces: ws,
        ...(selected?.providerId ? { providerId: selected.providerId } : {}),
        ...(selected?.model ? { model: selected.model } : {}),
      });
      setThreads((prev) => [...prev, nt]);
      setSelectedThreadId(nt.id);
      setStatus((s) => ({ ...s, backend: "connected（/api）" }));
    } catch (e) {
      setStatus((s) => ({ ...s, backend: `新建失败：${toErrorMessage(e)}` }));
    }
  }, [online, selected, branches, selectedBranchId]);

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
      const drop = new Set<string>([id]);
      let grown = true;
      while (grown) {
        grown = false;
        for (const t of threads) {
          if (t.parentThreadId && drop.has(t.parentThreadId) && !drop.has(t.id)) {
            drop.add(t.id);
            grown = true;
          }
        }
      }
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

  // 开子会话：点“+”只打开弹窗（title/task/kind/provider/model），
  // 确认后 POST /api/threads/{id}/subthreads 透传 providerId/model，取消不发送。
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
          ...(input.providerId ? { providerId: input.providerId } : {}),
          ...(input.model ? { model: input.model } : {}),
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
          const nt = await createThread(wsDialog.branchId, {
            title: NEW_THREAD_TITLE,
            workspaces: [{ path }],
            ...(selected?.providerId ? { providerId: selected.providerId } : {}),
            ...(selected?.model ? { model: selected.model } : {}),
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
    [wsDialog, selected],
  );

  // 状态栏变更：live 下组合选择（provider / model）走一次后端
  // POST /api/providers/current（model 为空守后端配置值）；
  // 离线时纯本地。切换失败回滚选择并提示。
  const handleStatusChange = useCallback(
    async (next: StatusInfo) => {
      if (!online) {
        setStatus(next);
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
        // 默认项 model 为空串：不传 model，守后端配置值。
        const info = await switchProvider(next.provider, next.model ? next.model : undefined);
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
    },
    [online, status],
  );

  const handleSend = useCallback(
    async (text: string) => {
      if (!selected || sending) return;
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
        await promptThread(selected.id, text);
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
    [selected, sending],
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
        onSelectBranch={handleSelectBranch}
        onSelectThread={handleSelectThread}
        onCreate={handleCreate}
        onDelete={handleDelete}
        onArchive={handleArchive}
        onSpawn={handleSpawn}
        showArchived={showArchived}
        onToggleArchived={() => setShowArchived((v) => !v)}
        archivedCount={archivedCount}
        onOpenSettings={() => setSettingsOpen(true)}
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
          const target = threads.find((t) => t.id === spawnTarget);
          return (
            <SpawnDialog
              threadId={spawnTarget}
              threadTitle={target?.title || spawnTarget}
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
