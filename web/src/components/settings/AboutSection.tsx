// 关于页：品牌头图 + 版本信息（含最近发布说明）+ 外链网格 + 技术栈。
// 版本走 api/client 的 fetchVersion(false)（读后端缓存）；离线或 updater 不可用时降级为「—」并给一句状态，不报错不刷屏。
import { useEffect, useState } from "react";
import { fetchVersion } from "../../api/client";
import { useT } from "../../i18n";
import type { VersionInfo } from "../../types";
import PixelTree from "../PixelTree";
import { ui } from "../primitives";

const REPO = "https://github.com/xcrong/tree";

function fmtDate(s?: string) {
  if (!s) return "";
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return s.slice(0, 10);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export default function AboutSection({ online }: { online: boolean }) {
  const t = useT();
  const [info, setInfo] = useState<VersionInfo | null>(null);
  useEffect(() => {
    if (!online) return;
    let alive = true;
    fetchVersion(false)
      .then((v) => {
        if (alive) setInfo(v);
      })
      .catch(() => {
        // 离线或 updater 不可用时保持降级展示，不报错不刷屏
      });
    return () => {
      alive = false;
    };
  }, [online]);

  const current = info?.currentVersion || "—";
  const latest = info?.latestVersion || "";
  const date = fmtDate(info?.publishedAt);
  const status = !online
    ? t("后端不可达")
    : !info
      ? t("未检查")
      : info.hasUpdate
        ? t("有新版 {latest}", { latest })
        : t("已是最新");
  const statusCls = !online || !info ? `${ui.badge} ${ui.isNeutral}` : info.hasUpdate ? `${ui.badge} ${ui.isAccent}` : `${ui.badge} ${ui.isOk}`;
  const links = [
    { label: t("仓库"), href: REPO, desc: t("xcrong/tree · 源码与 issue") },
    { label: t("发布记录"), href: `${REPO}/releases`, desc: t("历次版本与更新说明") },
    { label: t("文档"), href: `${REPO}#readme`, desc: t("安装、使用与架构说明") },
    { label: t("许可证"), href: `${REPO}/blob/main/LICENSE`, desc: t("MIT License") },
  ];
  const stack = [
    { k: t("后端"), v: t("Go · 单二进制发布") },
    { k: t("前端"), v: t("React 19 · Vite · TypeScript") },
    { k: t("界面依赖"), v: t("Tiptap · xterm.js · KaTeX（均 MIT）") },
    { k: t("许可"), v: t("MIT License") },
  ];

  return (
    <>
      <section className={ui.setSection} aria-label={t("关于 TreeAgent")}>
        <div className="flex items-center gap-4 rounded-xl border border-line bg-panel p-4 max-[720px]:flex-col max-[720px]:items-start">
          <span className="inline-flex size-[72px] shrink-0 items-center justify-center rounded-lg bg-badge" aria-hidden="true">
            <PixelTree kind="oak" scale={2.2} />
          </span>
          <div className="flex min-w-0 flex-col gap-[2px]">
            <div className="flex flex-wrap items-center gap-2 text-lg font-bold tracking-[0.02em]">
              <span>TreeAgent</span>
              <span className={`${ui.badge} ${ui.isNeutral} ${ui.setMono}`}>tree</span>
              <span className={`${statusCls} ${ui.setMono}`}>v{current}</span>
            </div>
            <div className="text-sm text-dim">World is a Tree.</div>
            <p className="mt-1 mb-0 text-xs leading-[1.6] text-dim">
              {t("自托管、浏览器里的编码智能体工作台：Branch → Thread → SubThread 分层委派，Go 后端内嵌 React 前端，单二进制即可本地或服务器上运行。")}
            </p>
          </div>
        </div>
      </section>

      <section className={ui.setSection} aria-label={t("版本信息")}>
        <div className={ui.setSectionHead}>
          <h3 className={ui.setH}>{t("版本")}</h3>
        </div>
        <div className={ui.setCard}>
          <div className="flex min-w-0 items-baseline gap-3 border-t border-dashed border-line py-[6px] text-xs first:border-t-0">
            <span className="flex-[0_0_88px] text-dim">{t("当前版本")}</span>
            <span className={`min-w-0 flex-1 text-ink [word-break:break-word] ${ui.setMono}`}>{current}</span>
          </div>
          {latest && (
            <div className="flex min-w-0 items-baseline gap-3 border-t border-dashed border-line py-[6px] text-xs first:border-t-0">
              <span className="flex-[0_0_88px] text-dim">{t("最新版本")}</span>
              <span className={`min-w-0 flex-1 text-ink [word-break:break-word] ${ui.setMono}`}>{latest}</span>
            </div>
          )}
          {date && (
            <div className="flex min-w-0 items-baseline gap-3 border-t border-dashed border-line py-[6px] text-xs first:border-t-0">
              <span className="flex-[0_0_88px] text-dim">{t("发布时间")}</span>
              <span className={`min-w-0 flex-1 text-ink [word-break:break-word] ${ui.setMono}`}>{date}</span>
            </div>
          )}
          <div className="flex min-w-0 items-baseline gap-3 border-t border-dashed border-line py-[6px] text-xs first:border-t-0">
            <span className="flex-[0_0_88px] text-dim">{t("更新状态")}</span>
            <span className="min-w-0 flex-1 text-ink [word-break:break-word]">{status}</span>
          </div>
          {(info?.releaseName || info?.releaseBody) && (
            <div className="flex min-w-0 flex-col gap-2 border-t border-dashed border-line pt-2">
              {info.releaseName && <div className="text-sm font-semibold [overflow-wrap:anywhere]">{info.releaseName}</div>}
              {info.releaseBody && <pre className="m-0 max-h-[180px] overflow-y-auto rounded-md border border-line bg-base p-2 text-xs whitespace-pre-wrap text-ink [word-break:break-word]">{info.releaseBody}</pre>}
              {info.releaseURL && (
                <div className={ui.setRow}>
                  <a className={ui.btnGhost} href={info.releaseURL} target="_blank" rel="noopener noreferrer" style={{ textDecoration: "none" }}>
                    {t("查看完整发布说明")}
                  </a>
                </div>
              )}
            </div>
          )}
        </div>
      </section>

      <section className={ui.setSection} aria-label={t("相关链接")}>
        <div className={ui.setSectionHead}>
          <h3 className={ui.setH}>{t("链接")}</h3>
        </div>
        <div className="grid grid-cols-[repeat(2,minmax(0,1fr))] gap-2 max-[720px]:grid-cols-1">
          {links.map((l) => (
            <a key={l.label} className="flex min-w-0 flex-col gap-[2px] rounded-lg border border-line bg-panel px-3 py-2 [text-decoration-line:none] hover:border-accent hover:bg-accent-soft" href={l.href} target="_blank" rel="noopener noreferrer">
              <span className="text-sm font-semibold text-ink">{l.label}</span>
              <span className="text-xs text-dim [overflow-wrap:anywhere]">{l.desc}</span>
            </a>
          ))}
        </div>
      </section>

      <section className={ui.setSection} aria-label={t("技术栈")}>
        <div className={ui.setSectionHead}>
          <h3 className={ui.setH}>{t("技术栈")}</h3>
        </div>
        <div className={ui.setCard}>
          {stack.map((s) => (
            <div className="flex min-w-0 items-baseline gap-3 border-t border-dashed border-line py-[6px] text-xs first:border-t-0" key={s.k}>
              <span className="flex-[0_0_88px] text-dim">{s.k}</span>
              <span className="min-w-0 flex-1 text-ink [word-break:break-word]">{s.v}</span>
            </div>
          ))}
        </div>
      </section>
    </>
  );
}
