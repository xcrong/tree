import { useState } from "react";
import { getGitRemotes, gitRemote, toErrorMessage, type GitRemoteAction } from "../../api/client";
import { useT } from "../../i18n";
import { usePolling } from "../../hooks/usePolling";
import { log } from "../../log";
import type { GitRemote } from "../../types";
import { copyText } from "../../utils/clipboard";
import { ConfirmBar, Hint, OpError, RefreshButton, useGitOp } from "./shared";

// 「远端」页：添加表单 + 远端列表（fetch/push 地址分列，push 与 fetch 相同则只显示一条）。
export default function RemotesPage({
  threadId,
  tick,
  onRefresh,
}: {
  threadId: string;
  tick: number;
  onRefresh: () => void;
}) {
  const t = useT();
  const [remotes, setRemotes] = useState<GitRemote[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [formOpen, setFormOpen] = useState(false);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [pendingRemove, setPendingRemove] = useState("");
  const [copied, setCopied] = useState("");
  const { busy, opError, run } = useGitOp(threadId, onRefresh);

  usePolling(true, 8000, `${threadId}|${tick}`, (current) => {
    getGitRemotes(threadId)
      .then((list) => {
        if (!current()) return;
        setRemotes(list);
        setError("");
        setLoading(false);
      })
      .catch((e) => {
        if (!current()) return;
        log.warn("git_view.remotes_failed", "远端列表加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
        setLoading(false);
      });
  });

  const act = (action: GitRemoteAction, body?: { name?: string; url?: string }) =>
    void run(() => gitRemote(threadId, action, body), "git_view.remote_failed");

  const submit = () => {
    const n = name.trim();
    const u = url.trim();
    if (n === "" || u === "") return;
    void run(async () => {
      await gitRemote(threadId, "add", { name: n, url: u });
      setName("");
      setUrl("");
      setFormOpen(false);
    }, "git_view.remote_add_failed");
  };

  const copyUrl = (value: string) => {
    void copyText(value).then((ok) => {
      if (!ok) return;
      setCopied(value);
      window.setTimeout(() => setCopied((cur) => (cur === value ? "" : cur)), 1500);
    });
  };

  const renderList = () => {
    if (error !== "" && remotes === null) return <Hint text={error} />;
    if (remotes === null) return <Hint text={t("加载中…")} />;
    if (remotes.length === 0) return <Hint text={t("暂无远端")} />;
    return (
      <div className="gv-list">
        {remotes.map((r) => {
          const fetchUrl = r.fetchUrl ?? "";
          const pushUrl = r.pushUrl ?? "";
          const pushDistinct = pushUrl !== "" && pushUrl !== fetchUrl;
          return (
            <div className="gv-row gv-card-row" key={r.name}>
              <div className="gv-card-top">
                <span className="gv-card-title">{r.name}</span>
                <span className="gv-toolbar-spacer" />
                <button type="button" className="gv-btn" disabled={busy} onClick={() => act("fetch", { name: r.name })}>
                  {t("抓取")}
                </button>
                <button
                  type="button"
                  className="gv-btn is-danger"
                  disabled={busy}
                  onClick={() => setPendingRemove(r.name)}
                >
                  {t("删除")}
                </button>
              </div>
              <div className="gv-card-detail">
                {fetchUrl !== "" ? (
                  <>
                    <span className="gv-card-sub gv-card-ellipsis" title={fetchUrl}>
                      ↓ {fetchUrl}
                    </span>
                    <button type="button" className="gv-btn" onClick={() => copyUrl(fetchUrl)}>
                      {copied === fetchUrl ? t("已复制") : t("复制远端地址")}
                    </button>
                  </>
                ) : null}
              </div>
              {pushDistinct ? (
                <div className="gv-card-detail">
                  <span className="gv-card-sub gv-card-ellipsis" title={pushUrl}>
                    ↑ {pushUrl}
                  </span>
                  <button type="button" className="gv-btn" onClick={() => copyUrl(pushUrl)}>
                    {copied === pushUrl ? t("已复制") : t("复制远端地址")}
                  </button>
                </div>
              ) : null}
            </div>
          );
        })}
      </div>
    );
  };

  return (
    <div className="gv-pane gv-pane-full">
      <div className="gv-toolbar">
        <span className="gv-toolbar-title">{t("远端")}</span>
        <button type="button" className="gv-btn" disabled={busy} onClick={() => setFormOpen(true)}>
          {t("添加远端")}
        </button>
        <button
          type="button"
          className="gv-btn"
          disabled={busy || remotes === null || remotes.length === 0}
          onClick={() => act("fetchAll")}
        >
          {t("全部抓取")}
        </button>
        <span className="gv-toolbar-spacer" />
        <RefreshButton
          loading={loading}
          onRefresh={() => {
            setLoading(true);
            onRefresh();
          }}
        />
      </div>
      {formOpen ? (
        <div className="gv-form">
          <label className="gv-form-row">
            <span className="gv-form-label">{t("名称")}</span>
            <input
              className="gv-input"
              placeholder="origin"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="gv-form-row">
            <span className="gv-form-label">{t("地址")}</span>
            <input
              className="gv-input"
              placeholder="git@github.com:org/repo.git"
              value={url}
              onChange={(e) => setUrl(e.target.value)}
            />
          </label>
          <div className="gv-form-actions">
            <button
              type="button"
              className="gv-btn"
              onClick={() => {
                setFormOpen(false);
                setName("");
                setUrl("");
              }}
            >
              {t("取消")}
            </button>
            <button type="button" className="gv-btn" disabled={busy || name.trim() === "" || url.trim() === ""} onClick={submit}>
              {t("添加")}
            </button>
          </div>
        </div>
      ) : null}
      {pendingRemove !== "" ? (
        <ConfirmBar title={t("确定删除这个远端？")} detail={pendingRemove}>
          <button type="button" className="gv-btn" onClick={() => setPendingRemove("")}>
            {t("取消")}
          </button>
          <button
            type="button"
            className="gv-btn is-danger-solid"
            disabled={busy}
            onClick={() => {
              const target = pendingRemove;
              setPendingRemove("");
              act("remove", { name: target });
            }}
          >
            {t("删除")}
          </button>
        </ConfirmBar>
      ) : null}
      <OpError text={opError !== "" ? opError : remotes !== null ? error : ""} />
      {renderList()}
    </div>
  );
}
