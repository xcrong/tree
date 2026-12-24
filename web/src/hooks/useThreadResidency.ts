import { useCallback, useRef, type RefObject } from "react";

// messages 驻留 LRU（MRU 在前、上限 3）与保活集：threads 长期只存摘要，选中+最近 3 个才常驻全量。
export function useThreadResidency(selectedRef: RefObject<string>) {
  const recentRef = useRef<string[]>([]);
  const touchRecent = useCallback((id: string) => {
    if (!id) return;
    recentRef.current = [id, ...recentRef.current.filter((x) => x !== id)].slice(0, 3);
  }, []);
  // 驻留保活集：LRU 最近 3 个 ∪ 当前选中（选中永远保驻，哪怕刚被挤出 LRU）。
  const residentKeepIds = useCallback((): Set<string> => {
    const keep = new Set(recentRef.current);
    if (selectedRef.current) keep.add(selectedRef.current);
    return keep;
  }, [selectedRef]);
  return { recentRef, touchRecent, residentKeepIds };
}
