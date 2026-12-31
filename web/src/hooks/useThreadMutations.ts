import { useCallback, type RefObject } from "react";
import {
  archiveThread,
  compactThread,
  deleteThread,
  getThread,
  interruptThread,
  pauseThread,
  promptThread,
  queueThread,
  resumeThread,
  setThreadProvider,
  steerThread,
  switchProvider,
  toErrorMessage,
  type PromptBlock,
} from "../api/client";
import { collectSubtreeIds, landThreadFull } from "../api/threads";
import { terminalMessageText } from "../components/tailDrafts";
import { insertIntoThread } from "../components/tailInsert";
import { log } from "../log";
import { t } from "../i18n";
import type { Branch, ProviderInfo, SetBackend, StatusInfo, Thread } from "../types";
import { removeThreadSubtree } from "../utils/threadDelete";
import { showToast } from "../utils/toast";
import { RE_BUILTIN_BTW, RE_BUILTIN_COMPACT, RE_BUILTIN_NEW, RE_BUILTIN_QUEUE } from "../utils/appStorage";
import { activateTab, type ThreadTabs } from "../utils/mainView";
import type { LiveBuf } from "./liveBuf";
import { forgetScroll } from "./useScrollMemory";
import { focusAfterArchive, focusAfterDeleteThread } from "../utils/focusFallback";

// Thread 删除/归档、模型切换、发送/停止与终端文本通道：删除归档的副作用与焦点回落按最新快照算。
export function useThreadMutations({
  online,
  selected,
  selectedThreadId,
  selectedRef,
  status,
  derivedSelection,
  activeBranch,
  sending,
  stopping,
  pauseRequestedId,
  resumePendingId,
  setPauseRequestedId,
  setResumePendingId,
  openBranchIds,
  recentRef,
  branchesRef,
  threadsRef,
  setBackend,
  setSending,
  setStopping,
  setProviders,
  setThreads,
  setTabsByThread,
  setSelectedThreadId,
  setLiveMap,
  removeThreadTabs,
  refreshBranches,
  residentKeepIds,
  handleCreate,
  askBtw,
  openBtwHistory,
}: {
  online: boolean;
  selected?: Thread;
  selectedThreadId: string;
  selectedRef: RefObject<string>;
  status: StatusInfo;
  derivedSelection: Omit<StatusInfo, "backend" | "backendState">;
  activeBranch?: Branch;
  sending: boolean;
  stopping: boolean;
  /** 已请求暂停但状态尚未落到 paused 的窗口按 threadId 记，切 Thread 不串味。 */
  pauseRequestedId: string | null;
  /** 继续请求飞行中的 threadId。 */
  resumePendingId: string | null;
  setPauseRequestedId: React.Dispatch<React.SetStateAction<string | null>>;
  setResumePendingId: React.Dispatch<React.SetStateAction<string | null>>;
  openBranchIds: string[];
  recentRef: RefObject<string[]>;
  branchesRef: RefObject<Branch[]>;
  threadsRef: RefObject<Thread[]>;
  setBackend: SetBackend;
  setSending: React.Dispatch<React.SetStateAction<boolean>>;
  setStopping: React.Dispatch<React.SetStateAction<boolean>>;
  setProviders: React.Dispatch<React.SetStateAction<ProviderInfo[]>>;
  setThreads: React.Dispatch<React.SetStateAction<Thread[]>>;
  setTabsByThread: React.Dispatch<React.SetStateAction<Record<string, ThreadTabs>>>;
  setSelectedThreadId: React.Dispatch<React.SetStateAction<string>>;
  setLiveMap: React.Dispatch<React.SetStateAction<Record<string, LiveBuf>>>;
  removeThreadTabs: (drop: Set<string>) => void;
  refreshBranches: () => void;
  residentKeepIds: () => Set<string>;
  handleCreate: (branchId?: string) => Promise<boolean>;
  /** /btw <问题>：起一轮旁路提问（不进 prompt/steer）；回 true 表示成功（TailInput 清稿）。 */
  askBtw: (question: string) => Promise<boolean>;
  /** 裸 /btw：打开侧问历史面板。 */
  openBtwHistory: () => void;
}) {
  // 删除已过 Sidebar 就地弹窗两步确认，此处直接执行；
  // 级联语义：DELETE Thread 删整棵子树（SubThread 一并删），本地同步摘除整棵子树，SSE thread.deleted 兜底。
  // DELETE 要做磁盘级联删除，await 期间 SSE 可能已写入新 Thread/增量消息；回写一律走函数式更新，
  // 子树集与展示序以最新快照重算，不用点击那一刻的 threads/branches 闭包整表回写（否则并发新增被回滚）。
  const handleDelete = useCallback(
    async (id: string) => {
      try {
        await deleteThread(id);
      } catch (e) {
        log.warn("app.delete_thread_failed", `删除 Thread 失败 id=${id}`, e);
        showToast(t("删除失败：{msg}", { msg: toErrorMessage(e) }), "error");
        return;
      }
      // 副作用（tabs/滚动/最近）用最新快照算一次 drop；列表过滤在 updater 里按 prev 再算，
      // 晚到的子线程也不会漏摘。DELETE 已成功，此刻 state 里剩下的该子树条目就是本地要补摘的部分。
      const { drop } = removeThreadSubtree(threadsRef.current, id);
      recentRef.current = recentRef.current.filter((x) => !drop.has(x));
      forgetScroll(drop);
      removeThreadTabs(drop);
      setThreads((prev) => removeThreadSubtree(prev, id).next);
      refreshBranches();
      // 焦点落到展示序里紧挨着上面的存活项（删首个则取下面），不再跳首个。
      // 归档区删除选中归档项：该项不在活跃序内 neighbor 为空，回落活跃序首项。
      // 焦点只从侧栏可见（已展开）Branch 的展示序里回落，防落到未展开 Branch 的不可见 Thread。
      // 展示序同样按最新快照算，避免并发新建/删除让邻位错位。
      const focus = focusAfterDeleteThread(branchesRef.current, openBranchIds, threadsRef.current, drop, id);
      setSelectedThreadId((prev) => (drop.has(prev) ? focus : prev));
    },
    [openBranchIds, removeThreadTabs, refreshBranches, setThreads, setSelectedThreadId, branchesRef, recentRef, threadsRef],
  );

  const handleArchive = useCallback(
    async (id: string, archived: boolean) => {
      try {
        await archiveThread(id, archived);
      } catch (e) {
        log.warn("app.archive_thread_failed", `${archived ? "归档" : "取消归档"} Thread 失败 id=${id}`, e);
        showToast(archived ? t("归档失败：{msg}", { msg: toErrorMessage(e) }) : t("取消归档失败：{msg}", { msg: toErrorMessage(e) }), "error");
        return;
      }
      // 与后端同口径：顶层目标整棵子树翻转，SubThread 目标单条翻转。
      setThreads((prev) => {
        const target = prev.find((t) => t.id === id);
        const subtree = target && !target.parentThreadId ? collectSubtreeIds(prev, id) : new Set([id]);
        // 取消归档只把本地仍在归档态的条目乐观翻成 pending：未归档条目保持后端口径，
        // 否则已靠 SSE 收敛成终态的子项会被这次乐观写压回 pending（随后只有父节点 getThread 兜底收敛）；
        // 真实状态由 SSE thread.archived + 随后的 getThread 快照收敛，不在本地猜。
        return prev.map((t) =>
          subtree.has(t.id)
            ? {
                ...t,
                status: archived
                  ? ("archived" as const)
                  : t.status === "archived"
                    ? ("pending" as const)
                    : t.status,
              }
            : t,
        );
      });
      getThread(id)
        .then((full) => {
          const keep = residentKeepIds();
          setThreads((prev) => landThreadFull(prev, full, { keep }));
        })
        .catch((e) => log.warn("app.archive_refetch_failed", `归档后补拉失败 id=${id}`, e));
      refreshBranches();
      if (archived) {
        // 归档可能级联到子树：当前正在看的可以是目标本身，也可以是它的 SubThread。
        // 只在焦点受影响时回落，避免把无关的当前 Thread 切走；归档区不承载主视图焦点。
        const focus = focusAfterArchive(branchesRef.current, threadsRef.current, id, selectedRef.current);
        if (focus !== null) setSelectedThreadId(focus);
      }
    },
    [residentKeepIds, refreshBranches, setThreads, branchesRef, selectedRef, threadsRef, setSelectedThreadId],
  );

  // 状态栏=主模型（只改 Thread 显式）：子选中禁用。
  // 主：PUT /provider 改显式为唯一来源；POST /current 仅同步运行时快照做展示，不参与 Thread 主解析。
  // 返回契约：true=成功、string=失败原文（由调用方落面：底栏写 failed 态文案、设置页直显弹窗内联错误，
  // 本函数不再自写底栏/Toast 免双报）、false=无原文失败（离线/同项/空 provider 等无-op 守卫）。
  const switchMainModel = useCallback(
    async (next: StatusInfo): Promise<boolean | string> => {
      // 选择三字段已改为直派生：本函数只做后端写入（PUT/切快照），成功回写 threads/providers
      // 后派生自更新，下拉不再乐观双写；失败原文经返回值透传，三字段保持后端真值。
      if (!online) {
        return false;
      }
      if (selected?.parentThreadId) {
        return t("SubThread 模型请在设置的「默认模型」配");
      }
      if (
        next.provider === status.provider &&
        next.model === status.model &&
        (next.thinkingEffort ?? "") === (status.thinkingEffort ?? "")
      ) {
        return false;
      }
      if (!next.provider) {
        return false;
      }
      // 只改思考强度：不重切运行时快照，直接 PUT 三字段（provider/model 带现值以免误清/误改）。
      if (next.provider === status.provider && next.model === status.model) {
        if (!selectedThreadId) {
          return false;
        }
        try {
          const updated = await setThreadProvider(selectedThreadId, next.provider, next.model, next.thinkingEffort ?? "");
          setThreads((prev) => landThreadFull(prev, updated, { keep: residentKeepIds() }));
          return true;
        } catch (e) {
          log.warn("app.thinking_effort_failed", "思考强度修改失败 thread=" + selectedThreadId, e);
          return t("思考强度未改：{msg}", { msg: toErrorMessage(e) });
        }
      }
      try {
        const info = await switchProvider(next.provider, next.model ? next.model : undefined);
        const infoModel = info.model ?? "";
        setProviders((prev) => {
          const updated = prev.map((p) => ({ ...p, current: p.id === info.id }));
          if (!updated.some((p) => p.id === info.id)) {
            updated.push({ ...info, current: true });
          }
          return updated.map((p) => (p.id === info.id ? { ...p, ...info, current: true } : p));
        });
        if (selectedThreadId) {
          try {
            const updated = await setThreadProvider(selectedThreadId, info.id, infoModel, next.thinkingEffort ?? "");
            setThreads((prev) => landThreadFull(prev, updated, { keep: residentKeepIds() }));
          } catch (e) {
            log.warn("app.thread_model_failed", "Thread 模型修改失败 thread=" + selectedThreadId + " provider=" + info.id + " model=" + infoModel, e);
            return t("Thread 模型未改：{msg}", { msg: toErrorMessage(e) });
          }
        }
        return true;
      } catch (e) {
        log.warn("app.provider_switch_failed", `切换 provider 失败 provider=${next.provider} model=${next.model ?? ""}`, e);
        return t("切换失败：{msg}", { msg: toErrorMessage(e) });
      }
    },
    [online, status, selected, selectedThreadId, residentKeepIds, setThreads, setProviders],
  );
  const handleStatusChange = useCallback(
    (next: StatusInfo) => {
      // 底栏面：switchMainModel 只透传原文，本入口落底栏（failed 态）（设置页入口则由 Settings 内联直显，不写底栏免双报）。
      void switchMainModel(next).then((r) => {
        if (typeof r === "string" && r !== "") {
          setBackend("failed", r);
          showToast(r, "error");
        }
      });
    },
    [switchMainModel, setBackend],
  );
  // 设置页模型点击与底栏右下角同口径：同一三步链（切快照+改当前 Thread 显式），
  // 思考强度沿用当前选择；当前选中组合由 Settings 的 currentSelection 禁点同项。
  // 后端状态/文案直接取 status（同源不再额外透传一份，避免双份真相）。
  const handleSettingsSwitchModel = useCallback(
    (providerId: string, model: string) =>
      switchMainModel({
        provider: providerId,
        model,
        thinkingEffort: derivedSelection.thinkingEffort,
        backendState: status.backendState,
        backend: status.backend,
      }),
    [switchMainModel, derivedSelection, status],
  );

  // 发送：内置 /new、/compact、/btw、/queue 先拦截（不进 prompt/steer），其余空闲走 prompt、跑中走 steer。
  // 返回成功与否供 TailInput 决定清稿与否：成功 true（TailInput 才清），失败 false 留稿。
  // stopping 飞行中禁发（底栏停止与发送互斥）；sending 仍是全局短闸。
  const handleSend = useCallback(
    async (blocks: PromptBlock[]): Promise<boolean> => {
      if (sending || stopping || blocks.length === 0) return false;
      // 内置命令只看首个 text 块（trim 后），避免正文里提到 /new、/compact 时误触发。
      const first = blocks.find((b) => b.kind === "text")?.text?.trim() ?? "";
      // /new：后跟空格/参数一律忽略，同 Branch 新建 Thread（复用 handleCreate 的模型继承与切选中逻辑）。
      if (RE_BUILTIN_NEW.test(first)) {
        return await handleCreate(activeBranch?.id);
      }
      // /compact[ soft]：默认（空/snapshot/local）走无 LLM 本地归档，soft 才传 mode 走 LLM 摘要；成功后拉全量刷新，失败展示后端文案。
      if (RE_BUILTIN_COMPACT.test(first) && selected) {
        const arg = first.slice("/compact".length).trim().toLowerCase();
        const mode = arg === "soft" ? "soft" : undefined;
        setBackend("busy", t("compact 中…"));
        try {
          const r = await compactThread(selected.id, mode);
          const fresh = await getThread(selected.id);
          const keep = residentKeepIds();
          setThreads((prev) => landThreadFull(prev, fresh, { keep }));
          // 压缩已跑完：绿点 + 文案可见（notice 不是 idle，idle 会把这句反馈吞掉只在 title 里写空闲）。
          setBackend("notice", t("已压缩：{mode} {before} → {after} 条", { mode: r.mode, before: r.before, after: r.after }));
          return true;
        } catch (e) {
          log.warn("app.compact_failed", "compact 失败 thread=" + selected.id + " mode=" + (mode ?? "snapshot"), e);
          const msg = t("compact 失败：{msg}", { msg: toErrorMessage(e) });
          setBackend("failed", msg);
          showToast(msg, "error");
          return false;
        }
      }
      if (!selected) return false;
      // /btw <问题>：侧问不进主消息流（不走 prompt/steer、不碰 live/rev），只在旁路面板流式出答案；
      // 裸 /btw 打开历史面板。与 /new /compact 同口径先拦截，避免正文提到 /btw 时误触发。
      if (RE_BUILTIN_BTW.test(first)) {
        const question = first.replace(/^\s*\/btw(?:\s|$)/, "").trim();
        if (question === "") {
          openBtwHistory();
          return true;
        }
        return await askBtw(question);
      }
      // /queue <提示词>：跑中排进持久化 WakeQueue 等本轮终态后起新 turn（不中途 steer、不惊动在跑的流式内容），
      // 空闲直接按 prompt 起新 turn；跑中/空闲由后端按真实运行态分流。不设 busy、不 clear liveMap（口径同 steer）。
      if (RE_BUILTIN_QUEUE.test(first)) {
        let strippedFirst = false;
        const stripped: PromptBlock[] = [];
        for (const b of blocks) {
          if (!strippedFirst && b.kind === "text" && RE_BUILTIN_QUEUE.test(b.text)) {
            strippedFirst = true;
            const rest = b.text.replace(/^\s*\/queue(?:\s|$)/, "");
            if (rest.trim() !== "") stripped.push({ kind: "text", text: rest });
            continue;
          }
          stripped.push(b);
        }
        if (stripped.length === 0) {
          showToast(t("「/queue」需要一段提示词"), "error");
          return false;
        }
        setSending(true);
        try {
          await queueThread(selected.id, stripped);
          const fresh = await getThread(selected.id);
          const keep = residentKeepIds();
          setThreads((prev) => landThreadFull(prev, fresh, { keep }));
          return true;
        } catch (e) {
          log.warn("app.queue_failed", "queue 失败 thread=" + selected.id, e);
          const msg = t("排队失败：{msg}", { msg: toErrorMessage(e) });
          setBackend("failed", msg);
          showToast(msg, "error");
          return false;
        } finally {
          setSending(false);
        }
      }
      const isSteer = selected.status === "running";
      setSending(true);
      setBackend("busy", t("运行中…"));
      // 只在起新 turn（prompt）时清掉上轮残留增量，turn_started 会再建空增量。
      // steer 不发 turn_started，清 live 会把已流出的思考抹掉直到 reasoning_done 全量回填。
      if (!isSteer) {
        // 发消息会起新 turn（含从 paused/suspended 直接续跑）：清掉上一轮残留的暂停飞行态，
        // 否则同一 Thread 再变 running 时会被误显成「暂停中…」并禁重入暂停钮。
        setPauseRequestedId((cur) => (cur === selected.id ? null : cur));
        setLiveMap((prev) => {
          if (!(selected.id in prev)) return prev;
          const next = { ...prev };
          delete next[selected.id];
          return next;
        });
      }
      try {
        if (isSteer) {
          await steerThread(selected.id, blocks);
        } else {
          await promptThread(selected.id, blocks);
        }
        const fresh = await getThread(selected.id);
        const keep = residentKeepIds();
        setThreads((prev) => landThreadFull(prev, fresh, { keep }));
        return true;
      } catch (e) {
        log.warn("app.prompt_failed", (isSteer ? "steer" : "prompt") + " 失败 thread=" + selected.id, e);
        const msg = isSteer ? t("转向失败：{msg}", { msg: toErrorMessage(e) }) : t("发送失败：{msg}", { msg: toErrorMessage(e) });
        setBackend("failed", msg);
        showToast(msg, "error");
        return false;
      } finally {
        setSending(false);
      }
    },
    [selected, sending, stopping, setLiveMap, setPauseRequestedId, activeBranch, handleCreate, residentKeepIds, setThreads, setSending, setBackend, askBtw, openBtwHistory],
  );

  // 终端选中 -> Thread：插入 = 进该 Thread 的编辑器草稿并切过去，留空给用户加指令；
  // 走 insertIntoThread 统一通道：TailInput 已挂载（右侧面板插入时）只 dispatch 进编辑器、由其 onUpdate 落盘，
  // 未挂载（终端 Tab 下流区已卸载）回落 store + 落盘、切过去重挂载时从 store 装回——两路互斥才不会重复追加。
  // 直接发送走同一 handleSend（空闲 prompt、跑中 steer），正忙发不出去时回落到插入，选中文本绝不丢。
  const handleInsertTerminalText = useCallback(
    (raw: string) => {
      if (!selectedThreadId) return;
      const message = terminalMessageText(raw);
      if (message === "") return;
      insertIntoThread(selectedThreadId, message);
      setTabsByThread((prev) => activateTab(prev, selectedThreadId, "thread"));
    },
    [selectedThreadId, setTabsByThread],
  );
  const handleSendTerminalText = useCallback(
    async (raw: string) => {
      const message = terminalMessageText(raw);
      if (message === "") return;
      const ok = await handleSend([{ kind: "text", text: message }]);
      if (!ok) handleInsertTerminalText(raw);
    },
    [handleSend, handleInsertTerminalText],
  );

  // 底栏停止：只停选中 Thread/SubThread（后端主 ID 连带子 cancelDFS，子只自身）。
  // 跑中删保护不受影响（DELETE 仍 409）。
  const handleStop = useCallback(async () => {
    if (!selected || selected.status !== "running" || stopping) return;
    setStopping(true);
    try {
      await interruptThread(selected.id);
    } catch (e) {
      log.warn("app.stop_failed", "停止失败 thread=" + selected.id, e);
      const msg = t("停止失败：{msg}", { msg: toErrorMessage(e) });
      setBackend("failed", msg);
      showToast(msg, "error");
    } finally {
      setStopping(false);
    }
  }, [selected, stopping, setBackend, setStopping]);

  // 底栏暂停：协作式请求，后端在下一个安全边界才把 running 置成 paused；
  // 请求成功后仍用 pauseRequestedId 撑住「已请求、状态暂时仍是 running」窗口的「暂停中…」与禁重入，
  // 直到 SSE thread.interrupted(paused/suspended) 或其它终态把状态带离 running。409/404 直接展示后端中文 {error}。
  const handlePause = useCallback(async () => {
    if (!selected || selected.status !== "running" || stopping || pauseRequestedId === selected.id) return;
    setPauseRequestedId(selected.id);
    try {
      await pauseThread(selected.id);
    } catch (e) {
      setPauseRequestedId((cur) => (cur === selected.id ? null : cur));
      log.warn("app.pause_failed", "暂停失败 thread=" + selected.id, e);
      const msg = t("暂停失败：{msg}", { msg: toErrorMessage(e) });
      setBackend("failed", msg);
      showToast(msg, "error");
    }
  }, [selected, stopping, pauseRequestedId, setPauseRequestedId, setBackend]);

  // 底栏继续：paused/suspended 置回 running 并续跑；乐观切回 running 再补拉全量对齐后端真值。
  const handleResume = useCallback(async () => {
    if (!selected || (selected.status !== "paused" && selected.status !== "suspended") || resumePendingId === selected.id) return;
    setResumePendingId(selected.id);
    try {
      await resumeThread(selected.id);
      setPauseRequestedId((cur) => (cur === selected.id ? null : cur));
      setThreads((prev) => prev.map((x) => (x.id === selected.id ? { ...x, status: "running" as const } : x)));
      getThread(selected.id)
        .then((full) => setThreads((prev) => landThreadFull(prev, full, { keep: residentKeepIds() })))
        .catch((e) => log.warn("app.resume_refetch_failed", "继续后补拉失败 thread=" + selected.id, e));
    } catch (e) {
      log.warn("app.resume_failed", "继续失败 thread=" + selected.id, e);
      const msg = t("继续失败：{msg}", { msg: toErrorMessage(e) });
      setBackend("failed", msg);
      showToast(msg, "error");
    } finally {
      setResumePendingId((cur) => (cur === selected.id ? null : cur));
    }
  }, [selected, resumePendingId, setPauseRequestedId, setResumePendingId, setThreads, residentKeepIds, setBackend]);

  const handleSidebarDelete = useCallback((id: string) => { void handleDelete(id); }, [handleDelete]);
  const handleSidebarArchive = useCallback((id: string, archived: boolean) => { void handleArchive(id, archived); }, [handleArchive]);
  // StatusBar 当前非 memo，也一并稳定引用：避免日后包 memo 时再被 inline 击穿。
  const handleStatusBarChange = useCallback((next: StatusInfo) => { void handleStatusChange(next); }, [handleStatusChange]);
  const handleStatusBarStop = useCallback(() => { void handleStop(); }, [handleStop]);
  const handleStatusBarPause = useCallback(() => { void handlePause(); }, [handlePause]);

  return {
    handleDelete,
    handleArchive,
    handleSend,
    handleInsertTerminalText,
    handleSendTerminalText,
    handleSettingsSwitchModel,
    handleSidebarDelete,
    handleSidebarArchive,
    handleStatusBarChange,
    handleStatusBarStop,
    handleStatusBarPause,
    handleResume,
  };
}
