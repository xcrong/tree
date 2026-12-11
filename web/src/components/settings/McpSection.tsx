// MCP 只读区（设置页 MCP 标签）：服务器状态 + 已注册工具列表。
// 一期只读：不增删改配置（改 ~/.config/tree/mcp.toml 后重启生效）。
// 离线（online=false 或拉取失败）显示后端不可达；空列表显示暂无服务器。

import { useCallback, useEffect, useState } from "react";
import { getMCPServers, toErrorMessage } from "../../api/client";
import { log } from "../../log";
import type { MCPServerInfo } from "../../types";

export default function McpSection({ online }: { online: boolean }) {
  const [servers, setServers] = useState<MCPServerInfo[] | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    if (!online) {
      setError("后端不可达");
      setServers(null);
      return;
    }
    try {
      setServers(await getMCPServers());
      setError("");
    } catch (e) {
      log.warn("settings.mcp_load_failed", "MCP 服务器列表加载失败", e);
      setError(toErrorMessage(e));
      setServers(null);
    }
  }, [online]);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <section className="set-section" aria-label="MCP 服务器">
      <div className="set-section-head">
        <h3 className="set-h">MCP Servers</h3>
        <span className="set-note">只读展示 · 配置文件 ~/.config/tree/mcp.toml，改后重启生效</span>
      </div>
      {error !== "" && <div className="set-error">{error}</div>}
      {servers === null ? (
        error === "" ? (
          <div className="set-empty">加载中…</div>
        ) : null
      ) : servers.length === 0 ? (
        <div className="set-empty">暂无服务器</div>
      ) : (
        <div className="set-list">
          {servers.map((s) => (
            <div className="set-card" key={s.id}>
              <div className="set-card-head">
                <span className="set-id">{s.id}</span>
                {s.connected ? (
                  <span className="set-badge-ok">已连接</span>
                ) : s.enabled ? (
                  <span className="set-kind">未连接</span>
                ) : (
                  <span className="set-kind">已禁用</span>
                )}
              </div>
              <div className="set-meta set-mono">{s.url}</div>
              {s.error ? <div className="set-error">{s.error}</div> : null}
              {s.tools && s.tools.length > 0 ? (
                <div className="set-models">
                  {s.tools.map((t) => (
                    <div className="set-card-head" key={t.registeredName}>
                      <span className="set-id set-mono">{t.registeredName}</span>
                      {t.readOnly ? (
                        <span className="set-badge-ok">只读</span>
                      ) : (
                        <span className="set-kind">读写</span>
                      )}
                      {t.description ? (
                        <span className="set-meta">{t.description}</span>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : (
                <div className="set-note">暂无工具</div>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
