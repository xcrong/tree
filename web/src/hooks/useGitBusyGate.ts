import { createContext, useCallback, useContext, useMemo, useRef, useState } from "react";

// 状态栏推拉与各子页写操作打的是后端同一个工作区：共用一把 busy，否则前端两套状态
// 各自放行、并发撞后端 409。ref 是同一 tick 内的同步闸门（state 要等下次渲染才生效），
// 只在回调里读写，不在渲染期碰。
export type GitBusyGate = {
  busy: boolean;
  tryStart: () => boolean;
  end: () => void;
};

// App 顶层造闸门并经 Provider 下发：底栏 GitStatus 推拉与 GitView 各页写操作共用同一把。
export const GitBusyContext = createContext<GitBusyGate | null>(null);

export function useGitBusyGate(): GitBusyGate {
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const tryStart = useCallback(() => {
    if (busyRef.current) return false;
    busyRef.current = true;
    setBusy(true);
    return true;
  }, []);
  const end = useCallback(() => {
    busyRef.current = false;
    setBusy(false);
  }, []);
  return useMemo(() => ({ busy, tryStart, end }), [busy, tryStart, end]);
}

// 上游没挂 Provider（测试/独立渲染）时退回本地闸门，行为与共享态一致。
export function useGitGate(): GitBusyGate {
  const shared = useContext(GitBusyContext);
  const local = useGitBusyGate();
  return shared ?? local;
}
