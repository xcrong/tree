// MCP 只读区（设置页 MCP 标签）：服务器状态 + 已注册工具列表。
// 一期只读：不增删改配置（改 ~/.config/tree/mcp.toml 后重启生效）。
// 离线（online=false 或拉取失败）显示后端不可达；空列表显示暂无服务器。

import { useEffect, useState } from "react";
import { getMCPServers, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { log } from "../../log";
import type { MCPServerInfo } from "../../types";

export default function McpSection({ online }: { online: boolean }) {
  const t = useT();
  const [servers, setServers] = useState<MCPServerInfo[] | null>(null);
  const [error, setError] = useState("");

  // 拉取只在异步回调里落状态；离线态由渲染期派生（online 变 false 即显示不可达），
  // 不在 effect 里同步 setState（set-state-in-effect）。
  useEffect(() => {
    if (!online) return;
    let alive = true;
    getMCPServers()
      .then((list) => {
        if (!alive) return;
        setServers(list);
        setError("");
      })
      .catch((e) => {
        if (!alive) return;
        log.warn("settings.mcp_load_failed", "MCP 服务器列表加载失败", e);
        setError(toErrorMessage(e));
        setServers(null);
      });
    return () => {
      alive = false;
    };
  }, [online]);

  const shownError = online ? error : t("后端不可达");
  const shownServers = online ? servers : null;

  return (
    <section className="set-section" aria-label={t("MCP 服务器")}>
      <div className="set-section-head">
        <h3 className="set-h">{t("MCP 服务器")}</h3>
        <span className="set-note">{t("只读展示 · 配置文件 ~/.config/tree/mcp.toml，改后重启生效")}</span>
      </div>
      {shownError !== "" && <div className="set-error">{shownError}</div>}
      {shownServers === null ? (
        shownError === "" ? (
          <div className="set-empty">{t("加载中…")}</div>
        ) : null
      ) : shownServers.length === 0 ? (
        <div className="set-empty">{t("暂无服务器")}</div>
      ) : (
        <div className="set-list">
          {shownServers.map((s) => (
            <div className="set-card" key={s.id}>
              <div className="set-card-head">
                <span className="set-id">{s.id}</span>
                {s.connected ? (
                  <span className="set-badge-ok">{t("已连接")}</span>
                ) : s.enabled ? (
                  <span className="set-kind">{t("未连接")}</span>
                ) : (
                  <span className="set-kind">{t("已禁用")}</span>
                )}
              </div>
              <div className="set-meta set-mono">{s.url}</div>
              {s.error ? <div className="set-error">{s.error}</div> : null}
              {s.tools && s.tools.length > 0 ? (
                <div className="set-models">
                  {s.tools.map((tool) => (
                    <div className="set-card-head" key={tool.registeredName}>
                      <span className="set-id set-mono">{tool.registeredName}</span>
                      {tool.readOnly ? (
                        <span className="set-badge-ok">{t("只读")}</span>
                      ) : (
                        <span className="set-kind">{t("读写")}</span>
                      )}
                      {tool.description ? (
                        <span className="set-meta">{tool.description}</span>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : (
                <div className="set-note">{t("暂无工具")}</div>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
