import { useCallback, useEffect, useMemo, useState } from "react";
import Sidebar from "./components/Sidebar";
import BlockStream from "./components/BlockStream";
import Composer from "./components/Composer";
import StatusBar, { type StatusInfo } from "./components/StatusBar";
import { FileDiffBar } from "./components/blocks";
import type { Branch } from "./types";
import {
  getBranch,
  getHealth,
  listBranches,
  promptBranch,
  subscribeEvents,
} from "./api/client";
import { MOCK_BRANCHES, MOCK_DIFF_STAT, MOCK_FILES, MOCK_STATUS } from "./api/mock";

export default function App() {
  const [branches, setBranches] = useState<Branch[]>(MOCK_BRANCHES);
  const [selectedId, setSelectedId] = useState("b-sess-1");
  const [mockMode, setMockMode] = useState(true);
  const [sending, setSending] = useState(false);
  const [status, setStatus] = useState<StatusInfo>({
    provider: MOCK_STATUS.provider,
    model: MOCK_STATUS.model,
    usage: MOCK_STATUS.usage,
    backend: MOCK_STATUS.backend,
  });

  // 启动时尝试连后端：成功则用真实数据，失败则保持 mock 照常渲染。
  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await getHealth();
        const list = await listBranches();
        if (!cancelled && list.length > 0) {
          setBranches(list);
          setSelectedId(list[0].id);
          setMockMode(false);
          setStatus((s) => ({ ...s, backend: "connected（/api）" }));
        }
      } catch {
        if (!cancelled) setMockMode(true);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  // SSE：后端就绪后订阅增量事件；mock 模式下跳过。
  useEffect(() => {
    if (mockMode) return;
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
  }, [mockMode]);

  const selected = useMemo(
    () => branches.find((b) => b.id === selectedId),
    [branches, selectedId],
  );
  const childrenBranches = useMemo(
    () => branches.filter((b) => b.parentId === selectedId),
    [branches, selectedId],
  );

  const handleSend = useCallback(
    async (text: string) => {
      if (!selected) return;
      if (mockMode) {
        // mock：本地追加 user 消息，照常渲染整条链路。
        setBranches((prev) =>
          prev.map((b) =>
            b.id === selected.id
              ? {
                  ...b,
                  messages: [
                    ...b.messages,
                    {
                      Role: "user" as const,
                      Blocks: [
                        { Kind: "text" as const, Text: text, ToolID: "", Name: "", Args: "", IsErr: false },
                      ],
                    },
                  ],
                }
              : b,
          ),
        );
        return;
      }
      setSending(true);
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
    [mockMode, selected],
  );

  return (
    <div className="app">
      <Sidebar branches={branches} selectedId={selectedId} onSelect={setSelectedId} mockMode={mockMode} />
      <main className="main">
        <FileDiffBar files={MOCK_FILES} diffStat={MOCK_DIFF_STAT} />
        <div className="scroll">
          <BlockStream branch={selected} childrenBranches={childrenBranches} onOpenBranch={setSelectedId} />
        </div>
        <Composer disabled={!selected || selected.depth === 0} sending={sending} onSend={handleSend} />
      </main>
      <StatusBar status={status} onChange={setStatus} />
    </div>
  );
}
