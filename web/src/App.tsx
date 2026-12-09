import { useCallback, useEffect, useMemo, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import type { Branch, ProviderInfo } from "./types";
import {
  archiveBranch,
  createBranch,
  deleteBranch,
  forkBranch,
  getBranch,
  getHealth,
  listBranches,
  listProviders,
  promptBranch,
  subscribeEvents,
  switchProvider,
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
  useEffect(() => {
    if (!online) return;
    const off = subscribeEvents(
      (ev) => {
        if (!ev.branchId) return;
        if (ev.type === "branch.deleted") {
          const deletedId = ev.branchId;
          setBranches((prev) => prev.filter((x) => x.id !== deletedId));
          setSelectedId((prev) => (prev === deletedId ? "" : prev));
          return;
        }
        if (ev.type === "branch.created") {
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
        getBranch(ev.branchId)
          .then((b) =>
            setBranches((prev) =>
              prev.some((x) => x.id === b.id)
                ? prev.map((x) => (x.id === b.id ? b : x))
                : [...prev, b],
            ),
          )
          .catch(() => {
            // 删后竞态：全量拉取已无此分支，本地摘除。
            setBranches((prev) => prev.filter((x) => x.id !== ev.branchId));
            setSelectedId((prev) => (prev === ev.branchId ? "" : prev));
          });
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
    const goal = window.prompt("新会话目标？");
    if (goal === null || goal.trim() === "") return;
    try {
      const ws = selected?.workspaces ?? [];
      const nb = await createBranch({ goal: goal.trim(), workspaces: ws });
      setBranches((prev) => [...prev, nb]);
      setSelectedId(nb.id);
      setStatus((s) => ({ ...s, backend: "connected（/api）" }));
    } catch {
      setStatus((s) => ({ ...s, backend: "新建失败，见控制台" }));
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

  const handleFork = useCallback(async (parentId: string) => {
    const goal = window.prompt("子会话目标？");
    if (goal === null || goal.trim() === "") return;
    try {
      const nb = await forkBranch(parentId, { goal: goal.trim() });
      setBranches((prev) => [...prev, nb]);
      setSelectedId(nb.id);
    } catch {
      setStatus((s) => ({ ...s, backend: "新建子会话失败（已归档/满员/到顶？），见控制台" }));
    }
  }, []);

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
      try {
        await promptBranch(selected.id, text);
        const fresh = await getBranch(selected.id);
        setBranches((prev) => prev.map((b) => (b.id === fresh.id ? fresh : b)));
      } catch {
        // 联调期：失败不吞错，状态栏提示。
        setStatus((s) => ({ ...s, backend: "prompt 失败，见控制台" }));
      } finally {
        setSending(false);
      }
    },
    [selected, sending],
  );

  return (
    <div className="app">
      <Sidebar
        branches={visibleBranches}
        selectedId={selectedId}
        onSelect={handleSelect}
        onCreate={handleCreate}
        onDelete={handleDelete}
        onArchive={handleArchive}
        onFork={handleFork}
        showArchived={showArchived}
        onToggleArchived={() => setShowArchived((v) => !v)}
        archivedCount={archivedCount}
      />
      <main className="main">
        <div className="scroll">
          <BlockStream
            branch={selected}
            childrenBranches={childrenBranches}
            onOpenBranch={handleSelect}
            onSend={handleSend}
            sending={sending}
          />
        </div>
      </main>
      <StatusBar status={status} onChange={handleStatusChange} providers={providers} />
    </div>
  );
}
