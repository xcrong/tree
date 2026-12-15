import { useEffect, useRef, type Dispatch, type RefObject, type SetStateAction } from "react";
import { log } from "../log";
import {
  OPEN_BRANCHES_KEY,
  RIGHT_PANEL_WIDTH_KEY,
  SEL_THREAD_KEY,
  SIDEBAR_KEY,
  SIDEBAR_WIDTH_KEY,
} from "../utils/appStorage";
import { TABS_BY_THREAD_KEY, type ThreadTabs } from "../utils/mainView";

// hash 路由（无路由库）：选中 Thread ⇄ `#/t/{threadId}`，设置 tab 不入 hash。
// 解析容忍尾部 query/多余段，只取首段 id 并 decode；无匹配（含 `#/`、锚点、畸形）一律 ""=空选中。
export function threadIdFromHash(hash: string): string {
  try {
    const m = /^#\/t\/([^/?#]+)/.exec(hash);
    return m ? decodeURIComponent(m[1]) : "";
  } catch {
    return "";
  }
}

function hashForThreadId(id: string): string {
  return id ? `#/t/${encodeURIComponent(id)}` : "#/";
}

// App 布局/选中偏好的落盘：展开态、侧栏开合与宽度、右侧面板宽度、主视图 Tab 与
// 选中 Thread 切变即写 localStorage，刷新恢复（启动时做存在性过滤，见 useAppStartup）。
// 选中同时同步进 hash（与 localStorage 共存，localStorage 仍是无 hash 时的恢复源）：
// 历史语义二选一取 pushState——有意选中变化（点选/新建/删除回落等）push 一条，
// 后退/前进可达上一选中；冷启动对齐、hash 触发的应用（后退/前进/手动改链/失效降级）一律
// replaceState 或 no-op，不产生垃圾条目、也不把当前条目顶掉。push/replaceState 本身不触发
// hashchange，故写侧不会自激回环；读侧只听 hashchange（条目间仅 hash 不同，后退/前进必触发它）。
export function useAppPersistence({
  openBranchIds,
  sidebarOpen,
  sidebarWidth,
  rightPanelWidth,
  tabsByThread,
  selectedThreadId,
  setSelectedThreadId,
  startupReadyRef,
  hashApplyRef,
}: {
  openBranchIds: string[];
  sidebarOpen: boolean;
  sidebarWidth: number;
  rightPanelWidth: number;
  tabsByThread: Record<string, ThreadTabs>;
  selectedThreadId: string;
  setSelectedThreadId: Dispatch<SetStateAction<string>>;
  // 启动 ready 镜像（App 在 useAppStartup 后以 effect 同步）：本 hook 的 effect 在同 commit
  // 先于镜像更新跑，故 ready 当帧的选中变化仍按「启动中」口径处理，正好挡住启动恢复的回写。
  startupReadyRef: RefObject<boolean>;
  // hash 应用标记：读侧（hashchange/App 的 hash 恢复与失效降级）在 setSelected 前置 true，
  // 写侧见标记改走 replace 分支并消费掉；置位方必须保证选中真会变，否则标记残留误判下一变化。
  hashApplyRef: RefObject<boolean>;
}) {
  // 落地 hash 在首次渲染定格：启动完成前若它非空，写侧不覆写 URL（保留它等 App 在 ready 后
  // 按「存在才恢复、不存在才降级」裁决），避免启动恢复（只认 localStorage）先把落地条目冲掉。
  const initialHashIdRef = useRef(threadIdFromHash(window.location.hash));
  // hashchange 回调读最新选中做去重（回调注册时不随选中重绑，避免监听反复拆装）。
  const selectedMirrorRef = useRef(selectedThreadId);
  useEffect(() => {
    selectedMirrorRef.current = selectedThreadId;
  }, [selectedThreadId]);
  useEffect(() => {
    const onHashChange = () => {
      const id = threadIdFromHash(window.location.hash);
      if (id === selectedMirrorRef.current) return;
      hashApplyRef.current = true;
      setSelectedThreadId(id);
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, [hashApplyRef, setSelectedThreadId]);

  // 展开态持久化：切开合即写 localStorage，刷新恢复（启动时做存在性过滤）。
  useEffect(() => {
    try {
      localStorage.setItem(OPEN_BRANCHES_KEY, JSON.stringify(openBranchIds));
    } catch (e) {
      log.warn("storage.write_failed", "展开态持久化失败，不影响本次展开 key=" + OPEN_BRANCHES_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [openBranchIds]);
  useEffect(() => {
    // 手机抽屉的开关不落盘，避免覆盖桌面侧栏偏好。
    if (window.matchMedia("(max-width: 768px)").matches) return;
    try {
      localStorage.setItem(SIDEBAR_KEY, sidebarOpen ? "1" : "0");
    } catch (e) {
      log.warn("storage.write_failed", "侧栏开合持久化失败，不影响本次切换 key=" + SIDEBAR_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarOpen]);
  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_WIDTH_KEY, String(sidebarWidth));
    } catch (e) {
      log.warn("storage.write_failed", "侧栏宽度持久化失败，不影响本次拖拽 key=" + SIDEBAR_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [sidebarWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(RIGHT_PANEL_WIDTH_KEY, String(rightPanelWidth));
    } catch (e) {
      log.warn("storage.write_failed", "右侧终端面板宽度持久化失败，不影响本次拖拽 key=" + RIGHT_PANEL_WIDTH_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [rightPanelWidth]);
  useEffect(() => {
    try {
      localStorage.setItem(TABS_BY_THREAD_KEY, JSON.stringify(tabsByThread));
      // 旧版本的单值模型已失效：留着只会让回退版本读到错结构的记忆，顺手清掉。
      localStorage.removeItem("tree.mainViewByThread");
      localStorage.removeItem("tree.mainView");
      // 面板开合已并入 tabsByThread 按 Thread 存，旧全局单值键顺手清掉。
      localStorage.removeItem("tree.rightPanelOpen");
    } catch (e) {
      log.warn("storage.write_failed", "主视图 Tab 持久化/旧键清理失败，不影响本次切换 key=" + TABS_BY_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
  }, [tabsByThread]);
  useEffect(() => {
    try {
      if (selectedThreadId) localStorage.setItem(SEL_THREAD_KEY, selectedThreadId);
    } catch (e) {
      log.warn("storage.write_failed", "选中 Thread 持久化失败，不影响本次选中 key=" + SEL_THREAD_KEY, e);
      // 忽略无痕/禁用存储
    }
    // hash 写侧（与上方 localStorage 同 effect 同步）：URL 已等于目标即 no-op
    //（hashchange 应用时浏览器已先改 URL，正落在这一支，标记顺手消费）；
    // hash 应用/启动对齐走 replace，启动中且有落地 hash 时整段跳过保 hash；
    // 其余（ready 后的有意选中变化）pushState 进历史。
    try {
      const desired = hashForThreadId(selectedThreadId);
      const current = window.location.hash || "#/";
      const applying = hashApplyRef.current === true;
      hashApplyRef.current = false;
      if (current === desired) return;
      if (applying) {
        window.history.replaceState(null, "", desired);
        return;
      }
      if (!startupReadyRef.current) {
        if (initialHashIdRef.current !== "") return;
        window.history.replaceState(null, "", desired);
        return;
      }
      window.history.pushState(null, "", desired);
    } catch (e) {
      log.warn("storage.hash_write_failed", "选中 Thread hash 同步失败，不影响本次选中 id=" + selectedThreadId, e);
    }
  }, [selectedThreadId, startupReadyRef, hashApplyRef]);
}
