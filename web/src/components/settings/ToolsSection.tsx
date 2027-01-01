// 工具开关区（设置页「工具」标签）：已注册工具逐行开关 + 未注册的禁用名单只读展示。
// 关掉即拒：保存走 PUT /api/config/tools（落 [tools].disabled 并热生效），无保存按钮/无脏状态；
// 请求失败回滚勾选并显错误；离线派生同 McpSection（不在 effect 里同步 setState）。

import { useEffect, useState } from "react";
import { getToolsState, setToolsDisabled, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { log } from "../../log";
import type { ToolInfo, ToolsState } from "../../types";
import { ui } from "../primitives";

const DESC_LIMIT = 140;

function ToolDescription({ text }: { text: string }) {
  const t = useT();
  const [expanded, setExpanded] = useState(false);
  const isLong = text.length > DESC_LIMIT;
  return (
    <div className="text-xs text-dim [overflow-wrap:anywhere]">
      {isLong && !expanded ? `${text.slice(0, DESC_LIMIT)}…` : text}
      {isLong ? (
        <>
          {" "}
          <button type="button" className={`${ui.btn} ${ui.isGhost}`} onClick={() => setExpanded((v) => !v)}>
            {expanded ? t("收起") : t("展开")}
          </button>
        </>
      ) : null}
    </div>
  );
}

function normalizeDisabled(names: string[]): string[] {
  return Array.from(new Set(names.map((n) => n.trim()).filter((n) => n !== ""))).sort();
}

export default function ToolsSection({ online }: { online: boolean }) {
  const t = useT();
  const [state, setState] = useState<ToolsState | null>(null);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!online) return;
    let alive = true;
    getToolsState()
      .then((s) => {
        if (!alive) return;
        setState(s);
        setError("");
      })
      .catch((e) => {
        if (!alive) return;
        log.warn("settings.tools_load_failed", "工具开关状态加载失败", e);
        setError(toErrorMessage(e));
        setState(null);
      });
    return () => {
      alive = false;
    };
  }, [online]);

  const toggle = async (tool: ToolInfo, nextDisabled: boolean) => {
    if (!online || !state || saving) return;
    const prev = state;
    const next = normalizeDisabled(
      nextDisabled ? [...prev.disabled, tool.name] : prev.disabled.filter((n) => n !== tool.name),
    );
    setState({
      tools: prev.tools.map((x) => (x.name === tool.name ? { ...x, disabled: nextDisabled } : x)),
      disabled: next,
    });
    setSaving(true);
    setError("");
    try {
      setState(await setToolsDisabled(next));
    } catch (e) {
      log.warn("settings.tools_toggle_failed", "切换工具开关失败", e);
      setState(prev);
      setError(toErrorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const shownError = online ? error : t("后端不可达");
  const shownState = online ? state : null;
  const registered = new Set(shownState?.tools.map((x) => x.name) ?? []);
  const unregistered = shownState?.disabled.filter((n) => !registered.has(n)) ?? [];

  return (
    <section className={ui.setSection} aria-label={t("工具开关")}>
      <div className={ui.setSectionHead}>
        <h3 className={ui.setH}>{t("工具开关")}</h3>
        <span className={ui.setNote}>
          {t("配置落 ~/.config/tree/config.toml 的 [tools] disabled，保存即热生效。")}
        </span>
      </div>
      <p className={ui.setNote}>{t("关掉即拒：下一次请求工具消失，已有调用在执行点被拒。")}</p>
      {shownError !== "" && <div className={ui.setError}>{shownError}</div>}
      {shownState === null ? (
        shownError === "" ? (
          <div className={ui.setEmpty}>{t("加载中…")}</div>
        ) : null
      ) : (
        <>
          <h4 className={ui.setNote}>{t("已注册工具")}</h4>
          {shownState.tools.length === 0 ? (
            <div className={ui.setEmpty}>{t("暂无已注册工具")}</div>
          ) : (
            <div className={ui.setList}>
              {shownState.tools.map((tool) => (
                <div className={ui.setCard} key={tool.name}>
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <label className={`flex min-w-0 items-start gap-2 ${!online || saving ? "cursor-default opacity-60" : "cursor-pointer"}`}>
                      <input
                        className="mt-[2px] size-4 shrink-0 accent-[var(--tree-accent)]"
                        type="checkbox"
                        role="switch"
                        checked={!tool.disabled}
                        disabled={!online || saving}
                        aria-label={t("切换工具 {name}", { name: tool.name })}
                        onChange={() => void toggle(tool, !tool.disabled)}
                      />
                      <span className="flex min-w-0 flex-col gap-[2px]">
                        <span className={`text-sm text-ink ${ui.setMono}`}>{tool.name}</span>
                      </span>
                    </label>
                    {tool.readOnly ? (
                      <span className={ui.setBadgeOk}>{t("只读")}</span>
                    ) : (
                      <span className={ui.setKind}>{t("读写")}</span>
                    )}
                    {tool.disabled ? <span className={ui.setKind}>{t("已禁用")}</span> : null}
                  </div>
                  {tool.description ? <ToolDescription text={tool.description} /> : null}
                </div>
              ))}
            </div>
          )}
          {unregistered.length > 0 && (
            <>
              <h4 className={ui.setNote}>{t("未注册但已禁用的工具")}</h4>
              <p className={ui.setNote}>
                {t("这些名字当前不在注册表中（例如尚未连接的 MCP 工具），仍按名禁用；连接后自动保持关闭。")}
              </p>
              <div className={ui.setRow}>
                {unregistered.map((name) => (
                  <span className={`${ui.setKind} ${ui.setMono}`} key={name}>
                    {name}
                  </span>
                ))}
              </div>
            </>
          )}
        </>
      )}
    </section>
  );
}
