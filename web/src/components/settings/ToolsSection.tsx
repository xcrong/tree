// 工具开关区（设置页「工具」标签）：已注册工具逐行开关 + 未注册的禁用名单只读展示。
// 关掉即拒：保存走 PUT /api/config/tools（落 [tools].disabled 并热生效），无保存按钮/无脏状态；
// 请求失败回滚勾选并显错误；离线派生同 McpSection（不在 effect 里同步 setState）。

import { useEffect, useState } from "react";
import { getToolsState, setToolsDisabled, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { log } from "../../log";
import type { ToolInfo, ToolsState } from "../../types";

const DESC_LIMIT = 140;

function ToolDescription({ text }: { text: string }) {
  const t = useT();
  const [expanded, setExpanded] = useState(false);
  const isLong = text.length > DESC_LIMIT;
  return (
    <div className="set-meta">
      {isLong && !expanded ? `${text.slice(0, DESC_LIMIT)}…` : text}
      {isLong ? (
        <>
          {" "}
          <button type="button" className="btn is-ghost" onClick={() => setExpanded((v) => !v)}>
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
    <section className="set-section" aria-label={t("工具开关")}>
      <div className="set-section-head">
        <h3 className="set-h">{t("工具开关")}</h3>
        <span className="set-note">
          {t("配置落 ~/.config/tree/config.toml 的 [tools] disabled，保存即热生效。")}
        </span>
      </div>
      <p className="set-note">{t("关掉即拒：下一次请求工具消失，已有调用在执行点被拒。")}</p>
      {shownError !== "" && <div className="set-error">{shownError}</div>}
      {shownState === null ? (
        shownError === "" ? (
          <div className="set-empty">{t("加载中…")}</div>
        ) : null
      ) : (
        <>
          <h4 className="set-note">{t("已注册工具")}</h4>
          {shownState.tools.length === 0 ? (
            <div className="set-empty">{t("暂无已注册工具")}</div>
          ) : (
            <div className="set-list">
              {shownState.tools.map((tool) => (
                <div className="set-card" key={tool.name}>
                  <div className="set-card-head">
                    <label className={`set-toggle-row${!online || saving ? " is-disabled" : ""}`}>
                      <input
                        type="checkbox"
                        role="switch"
                        checked={!tool.disabled}
                        disabled={!online || saving}
                        aria-label={t("切换工具 {name}", { name: tool.name })}
                        onChange={() => void toggle(tool, !tool.disabled)}
                      />
                      <span className="set-toggle-text">
                        <span className="set-toggle-title set-mono">{tool.name}</span>
                      </span>
                    </label>
                    {tool.readOnly ? (
                      <span className="set-badge-ok">{t("只读")}</span>
                    ) : (
                      <span className="set-kind">{t("读写")}</span>
                    )}
                    {tool.disabled ? <span className="set-kind">{t("已禁用")}</span> : null}
                  </div>
                  {tool.description ? <ToolDescription text={tool.description} /> : null}
                </div>
              ))}
            </div>
          )}
          {unregistered.length > 0 && (
            <>
              <h4 className="set-note">{t("未注册但已禁用的工具")}</h4>
              <p className="set-note">
                {t("这些名字当前不在注册表中（例如尚未连接的 MCP 工具），仍按名禁用；连接后自动保持关闭。")}
              </p>
              <div className="set-row">
                {unregistered.map((name) => (
                  <span className="set-kind set-mono" key={name}>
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
