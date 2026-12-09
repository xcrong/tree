// 底瘦状态栏：单个组合选择器 provider / model + usage/状态。
// 选项全部来自后端 GET /api/providers（每个供应商 × 其有效模型列表，去重合并 model 置首位；
// 无模型数据的供应商仅一项“id / （默认）”），文案格式 `provider / model`；
// 当前生效项沿用后端 current 口径（provider 对且 model 对），由 App 传入的 status 回显；
// 离线时下拉仅占位（“—”），不提供可选手感。

import type { ChangeEvent } from "react";
import type { ProviderInfo } from "../types";

export interface StatusInfo {
  provider: string;
  model: string;
  usage: string;
  backend: string;
}

// 组合项 value 编码分隔符（U+001F，providerId 与 model 均不可能包含该字符）。
const SEP = "\u001f";

interface Combo {
  providerId: string;
  // null=默认项（选中后不传 model，守后端配置值）；非空=具体模型。
  model: string | null;
  label: string;
  value: string;
}

// 有效模型列表：model 与 models[] 去重合并，model 置首位，空串过滤。
function effectiveModels(p: ProviderInfo): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (m?: string) => {
    if (m && !seen.has(m)) {
      seen.add(m);
      out.push(m);
    }
  };
  push(p.model);
  for (const m of p.models ?? []) push(m);
  return out;
}

export default function StatusBar({
  status,
  onChange,
  providers,
}: {
  status: StatusInfo;
  onChange: (s: StatusInfo) => void;
  providers?: ProviderInfo[];
}) {
  const live = (providers ?? []).length > 0;

  // 组合项：每个供应商 × 其有效模型列表；无模型数据仅一项默认。
  const combos: Combo[] = [];
  for (const p of providers ?? []) {
    const eff = effectiveModels(p);
    if (eff.length === 0) {
      combos.push({
        providerId: p.id,
        model: null,
        label: `${p.id} / （默认）`,
        value: `${p.id}${SEP}`,
      });
    } else {
      for (const m of eff) {
        combos.push({
          providerId: p.id,
          model: m,
          label: `${p.id} / ${m}`,
          value: `${p.id}${SEP}${m}`,
        });
      }
    }
  }
  // 回显兜底：status 指向的组合不在列表里时（如后端新增/旧快照），补一项保证下拉不丢回显。
  if (
    status.provider &&
    !combos.some((c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""))
  ) {
    const m = status.model ?? "";
    combos.push({
      providerId: status.provider,
      model: m || null,
      label: m ? `${status.provider} / ${m}` : `${status.provider} / （默认）`,
      value: `${status.provider}${SEP}${m}`,
    });
  }

  const hit = combos.find(
    (c) => c.providerId === status.provider && (c.model ?? "") === (status.model ?? ""),
  );
  const selectedValue = hit ? hit.value : "";

  const handleSelect = (e: ChangeEvent<HTMLSelectElement>) => {
    const raw = e.target.value;
    if (!raw) return;
    const idx = raw.indexOf(SEP);
    const providerId = idx >= 0 ? raw.slice(0, idx) : raw;
    const model = idx >= 0 ? raw.slice(idx + SEP.length) : "";
    // 默认项 model 为空串：App 侧视为空守后端值，不传 model。
    onChange({ ...status, provider: providerId, model });
  };

  // 后端状态平时不占位：只有非空闲态（running/失败/离线等）才显示，
  // 空闲 connected（/api）不渲染。
  const showBackend = status.backend !== "" && status.backend !== "connected（/api）";

  return (
    <footer className="statusbar">
      <label className="status-item" title="供应商 / 模型">
        <select value={selectedValue} onChange={handleSelect} disabled={!live}>
          {(!live || selectedValue === "") && (
            <option key="" value="">
              —
            </option>
          )}
          {combos.map((c) => (
            <option key={c.value} value={c.value}>
              {c.label}
            </option>
          ))}
        </select>
      </label>
      <span className="status-item dim">{status.usage}</span>
      {showBackend && <span className="status-item dim">{status.backend}</span>}
    </footer>
  );
}
