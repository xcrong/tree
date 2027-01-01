// MCP 只读区（设置页 MCP 标签）：服务器状态 + 已注册工具列表。
// 一期只读：不增删改配置（改 ~/.config/tree/mcp.toml 后重启生效）。
// 离线（online=false 或拉取失败）显示后端不可达；空列表显示暂无服务器。

import { useEffect, useState } from "react";
import { getMCPServers, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { log } from "../../log";
import type { MCPServerInfo } from "../../types";
import { ui } from "../primitives";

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
    <section className={ui.setSection} aria-label={t("MCP 服务器")}>
      <div className={ui.setSectionHead}>
        <h3 className={ui.setH}>{t("MCP 服务器")}</h3>
        <span className={ui.setNote}>{t("只读展示 · 配置文件 ~/.config/tree/mcp.toml，改后重启生效")}</span>
      </div>
      {shownError !== "" && <div className={ui.setError}>{shownError}</div>}
      {shownServers === null ? (
        shownError === "" ? (
          <div className={ui.setEmpty}>{t("加载中…")}</div>
        ) : null
      ) : shownServers.length === 0 ? (
        <div className={ui.setEmpty}>{t("暂无服务器")}</div>
      ) : (
        <div className={ui.setList}>
          {shownServers.map((s) => (
            <div className={ui.setCard} key={s.id}>
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="text-sm font-semibold [overflow-wrap:anywhere]">{s.id}</span>
                {s.connected ? (
                  <span className={ui.setBadgeOk}>{t("已连接")}</span>
                ) : s.enabled ? (
                  <span className={ui.setKind}>{t("未连接")}</span>
                ) : (
                  <span className={ui.setKind}>{t("已禁用")}</span>
                )}
              </div>
              <div className={`text-xs text-dim [overflow-wrap:anywhere] ${ui.setMono}`}>{s.url}</div>
              {s.error ? <div className={ui.setError}>{s.error}</div> : null}
              {s.tools && s.tools.length > 0 ? (
                <div className="border-t border-dashed border-line pt-1">
                  {s.tools.map((tool) => (
                    <div className="flex min-w-0 flex-wrap items-center gap-2" key={tool.registeredName}>
                      <span className={`text-sm font-semibold [overflow-wrap:anywhere] ${ui.setMono}`}>{tool.registeredName}</span>
                      {tool.readOnly ? (
                        <span className={ui.setBadgeOk}>{t("只读")}</span>
                      ) : (
                        <span className={ui.setKind}>{t("读写")}</span>
                      )}
                      {tool.description ? (
                        <span className="text-xs text-dim [overflow-wrap:anywhere]">{tool.description}</span>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : (
                <div className={ui.setNote}>{t("暂无工具")}</div>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
