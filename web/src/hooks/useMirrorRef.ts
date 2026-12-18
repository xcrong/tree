import { useEffect, useRef } from "react";

// 最新值镜像：异步回调里同步读，不靠闭包旧值（与 useLiveFeed 的 threadsRef 同口径）。
// ref 只在 commit 后同步（render 期写 ref 会被 react/refs 拦）；同 commit 里声明的
// effect 按书写序跑，读该 ref 的 effect 写在调用之后即可读到最新值。
export function useMirrorRef<T>(value: T): { current: T } {
  const ref = useRef(value);
  useEffect(() => {
    ref.current = value;
  }, [value]);
  return ref;
}
