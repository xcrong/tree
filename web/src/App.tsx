import { useCallback, useEffect, useMemo, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import type { Branch, ProviderInfo } from "./types";
import {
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
  const [providerOptions, setProviderOptions] = useState<string[]>([]);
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
        setProviderOptions(ps.map((p) => p.id));
        setStatus({
          provider: cur?.id ?? "",
          model: cur?.model ?? "",
          usage: "—",
          backend: "connected（/api）",
        });
        setBranches(list);
        const firstId = list.length > 0 ? list[0].id : "";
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
  useEffect(() => {
    if (!online) return;
    const off = subscribeEvents(
      (ev) => {
        // 最小可用：收到某分支事件后拉取该分支全量刷新。
        if (ev.branchId) {
          getBranch(ev.branchId)
            .then((b) =>
              setBranches((prev) => prev.map((x) => (x.id === b.id ? b : x))),
            )
            .catch(() => {});
        }
      },
      () => {},
    );
    return off;
  }, [online]);

  const selected = useMemo(
    () => branches.find((b) => b.id === selectedId),
    [branches, selectedId],
  );
  const childrenBranches = useMemo(
    () => branches.filter((b) => b.parentId === selectedId),
    [branches, selectedId],
  );

  // 选分支：切选中 + 补拉全量（列表摘要无 messages，直接渲染会空流）。
  const handleSelect = useCallback((id: string) => {
    setSelectedId(id);
    getBranch(id)
      .then((b) => setBranches((prev) => prev.map((x) => (x.id === b.id ? b : x))))
      .catch(() => {});
  }, []);

  // 状态栏变更：live 下换 provider 走后端切换（只传 id，model 守后端配置）；
  // 离线时纯本地。切换失败回滚选择并提示。
  const handleStatusChange = useCallback(
    async (next: StatusInfo) => {
      if (online && next.provider !== status.provider) {
        try {
          const info = await switchProvider(next.provider);
          setProviderOptions((opts) => (opts.includes(info.id) ? opts : [...opts, info.id]));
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
      <Sidebar branches={branches} selectedId={selectedId} onSelect={handleSelect} />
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
      <StatusBar status={status} onChange={handleStatusChange} options={providerOptions} />
    </div>
  );
}
