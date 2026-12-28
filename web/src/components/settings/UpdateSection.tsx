// 软件更新区：当前版本 / 最新版本 / 状态徽 + 检查更新 / 立即更新 / 回滚。
// release notes 用 <pre> 原样展示（不做 markdown 渲染，防 XSS）。
// 不引新依赖，只调 api/client 的 fetchVersion/performUpdate/rollback。

import { useCallback, useEffect, useState } from "react";
import Dialog from "../Dialog";
import { fetchVersion, performUpdate, rollback, toErrorMessage } from "../../api/client";
import { useT } from "../../i18n";
import { log } from "../../log";
import { waitRestartThenReload } from "../../utils/restartReload";
import type { VersionInfo } from "../../types";
import styles from "./settings.module.css";
import ui from "../ui.module.css";

export default function UpdateSection({ online }: { online: boolean }) {
  const t = useT();
  const [info, setInfo] = useState<VersionInfo | null>(null);
  const [loading, setLoading] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [rolling, setRolling] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  // 二次确认走自绘弹窗，不用 window.confirm：桌面端（Wails/WKWebView）宿主
  // 没实现 runJavaScriptConfirmPanel，原生 confirm 直接返回 false（点了没反应）。
  const [confirm, setConfirm] = useState<"update" | "rollback" | null>(null);

  const load = useCallback(
    async (force: boolean) => {
      if (!online) {
        setError(t("后端不可达"));
        return;
      }
      // loading/error 的同步置位只由事件处理（点按钮）触发；进页首拉走下面 effect 的静默路径，
      // 避免 effect 里同步 setState 级联渲染（set-state-in-effect）。
      setLoading(true);
      setError("");
      try {
        setInfo(await fetchVersion(force));
      } catch (e) {
        log.warn("settings.update_check_failed", "检查更新失败", e);
        setError(toErrorMessage(e));
      } finally {
        setLoading(false);
      }
    },
    [online, t],
  );

  // 进设置页拉一次（非 force，读后端缓存即可；强制刷新走「检查更新」）。
  // 只在 await 回调里落状态，不同步 setState；离线时渲染期派生错误文案（见 shownError）。
  useEffect(() => {
    if (!online) return;
    let alive = true;
    fetchVersion(false)
      .then((v) => {
        if (!alive) return;
        setInfo(v);
        setError("");
      })
      .catch((e) => {
        if (!alive) return;
        log.warn("settings.update_check_failed", "检查更新失败", e);
        setError(toErrorMessage(e));
      });
    return () => {
      alive = false;
    };
  }, [online]);

  const shownError = online ? error : t("后端不可达");

  const busy = loading || updating || rolling || restarting;

  const handleCheck = () => {
    setNotice("");
    void load(true);
  };

  // 立即更新：二次确认走自绘弹窗，更新中禁用防连点；成功后等后端重启回来再自动刷新页面
  // （重启窗口里不调 load，否则必然误报「后端不可达」）。
  const handleUpdate = async () => {
    if (!info?.hasUpdate || updating) return;
    setUpdating(true);
    setError("");
    setNotice("");
    try {
      const r = await performUpdate();
      if (r.alreadyUpToDate) {
        setNotice(r.message || t("已是最新版"));
        await load(true);
        return;
      }
      setUpdating(false);
      setRestarting(true);
      setNotice(t("更新成功，正在重启，重启完成后页面会自动刷新。"));
      const reloaded = await waitRestartThenReload();
      setRestarting(false);
      if (!reloaded) setNotice(t("更新成功，但等待重启超时，请稍后手动刷新页面。"));
    } catch (e) {
      log.warn("settings.update_apply_failed", "在线更新失败", e);
      setError(toErrorMessage(e));
    } finally {
      setUpdating(false);
    }
  };

  const handleRollback = async () => {
    if (rolling) return;
    setRolling(true);
    setError("");
    setNotice("");
    try {
      const r = await rollback();
      setRolling(false);
      setRestarting(true);
      setNotice(t("{message}，正在重启，重启完成后页面会自动刷新。", { message: r.message || t("已回滚到上版") }));
      const reloaded = await waitRestartThenReload();
      setRestarting(false);
      if (!reloaded) setNotice(t("{message}，但等待重启超时，请稍后手动刷新页面。", { message: r.message || t("已回滚到上版") }));
    } catch (e) {
      log.warn("settings.update_rollback_failed", "回滚失败", e);
      setError(toErrorMessage(e));
    } finally {
      setRolling(false);
    }
  };

  // 状态徽：最新版（灰）| 有新版（蓝）| 检查失败（黄）。
  const badge = (() => {
    if (!info) return null;
    if (info.warning && !info.latestVersion) {
      return <span className={ui.setBadgeWarn}>{t("检查失败")}</span>;
    }
    if (info.hasUpdate) {
      return <span className={ui.setBadgeUp}>{t("有新版")}</span>;
    }
    return <span className={ui.setKind}>{t("最新版")}</span>;
  })();

  return (
    <section className={ui.setSection} aria-label={t("软件更新")}>
      <div className={ui.setSectionHead}>
        <h3 className={ui.setH}>{t("软件更新")}</h3>
        {badge}
      </div>
      {shownError !== "" && <div className={ui.setError}>{shownError}</div>}
      {notice !== "" && <div className={ui.setNote}>{notice}</div>}
      <div className={ui.setList}>
        <div className={ui.setCard}>
          <div className={styles.setCardHead}>
            <span className={ui.setNote}>{t("当前版本")}</span>
            <span className={ui.setMono}>{info?.currentVersion || "—"}</span>
          </div>
          <div className={styles.setCardHead}>
            <span className={ui.setNote}>{t("最新版本")}</span>
            <span className={ui.setMono}>
              {info?.latestVersion || "—"}
              {info?.cached ? <span className={ui.setNote}>{t("（缓存）")}</span> : null}
            </span>
          </div>
          {info?.warning ? <div className={ui.setNote}>{info.warning}</div> : null}
          <div className={ui.setRow}>
            <button className={ui.btnGhost} onClick={handleCheck} disabled={busy}>
              {loading ? t("检查中…") : t("检查更新")}
            </button>
            {info?.hasUpdate ? (
              <button className={ui.btnPrimary} onClick={() => setConfirm("update")} disabled={busy}>
                {updating ? t("更新中…") : restarting ? t("重启中…") : t("立即更新")}
              </button>
            ) : null}
            {info?.canRollback ? (
              <button className={ui.btnGhost} onClick={() => setConfirm("rollback")} disabled={busy}>
                {rolling ? t("回滚中…") : t("回滚到上版")}
              </button>
            ) : null}
          </div>
        </div>
        {info?.releaseBody ? (
          <div className={ui.setCard}>
            <div className={styles.setCardHead}>
              <span>{info.releaseName || info.latestVersion}</span>
              {info.releaseURL ? (
                <a href={info.releaseURL} target="_blank" rel="noreferrer">
                  {t("查看发布页")}
                </a>
              ) : null}
            </div>
            <pre className={styles.setPre}>
              {info.releaseBody}
            </pre>
          </div>
        ) : null}
      </div>
      <Dialog
        open={confirm !== null}
        label={confirm === "rollback" ? t("确认回滚") : t("确认更新")}
        onRequestClose={() => setConfirm(null)}
      >
        <p className={styles.setConfirmBody}>
          {confirm === "rollback"
            ? t("确定回滚到上版吗？回滚后服务会自动重启。")
            : t("确定从 {current} 更新到 {latest} 吗？更新后服务会自动重启。", {
                current: info?.currentVersion ?? "",
                latest: info?.latestVersion ?? "",
              })}
        </p>
        <div className={`${ui.setRow} ${styles.setConfirmActions}`}>
          <button className={ui.btnGhost} onClick={() => setConfirm(null)}>
            {t("取消")}
          </button>
          <button
            className={ui.btnPrimary}
            onClick={() => {
              const kind = confirm;
              setConfirm(null);
              if (kind === "rollback") void handleRollback();
              else void handleUpdate();
            }}
          >
            {confirm === "rollback" ? t("回滚到上版") : t("立即更新")}
          </button>
        </div>
      </Dialog>
    </section>
  );
}
