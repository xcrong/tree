// 关于页：品牌头图 + 版本信息（含最近发布说明）+ 外链网格 + 技术栈。
// 版本走 api/client 的 fetchVersion(false)（读后端缓存）；离线或 updater 不可用时降级为「—」并给一句状态，不报错不刷屏。
import { useEffect, useState } from "react";
import { fetchVersion } from "../../api/client";
import type { VersionInfo } from "../../types";
import PixelTree from "../PixelTree";

const REPO = "https://github.com/xcrong/tree";

const LINKS = [
  { label: "仓库", href: REPO, desc: "xcrong/tree · 源码与 issue" },
  { label: "发布记录", href: `${REPO}/releases`, desc: "历次版本与更新说明" },
  { label: "文档", href: `${REPO}#readme`, desc: "安装、使用与架构说明" },
  { label: "许可证", href: `${REPO}/blob/main/LICENSE`, desc: "MIT License" },
];

const STACK = [
  { k: "后端", v: "Go · 单二进制发布" },
  { k: "前端", v: "React 19 · Vite · TypeScript" },
  { k: "界面依赖", v: "Tiptap · xterm.js · KaTeX（均 MIT）" },
  { k: "许可", v: "MIT License" },
];

function fmtDate(s?: string) {
  if (!s) return "";
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return s.slice(0, 10);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export default function AboutSection({ online }: { online: boolean }) {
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
    ? "后端不可达"
    : !info
      ? "未检查"
      : info.hasUpdate
        ? `有新版 ${latest}`
        : "已是最新";
  const statusCls = !online || !info ? "badge is-neutral" : info.hasUpdate ? "badge is-accent" : "badge is-ok";

  return (
    <>
      <section className="set-section" aria-label="关于 TreeAgent">
        <div className="about-hero">
          <span className="about-hero-mark" aria-hidden="true">
            <PixelTree kind="oak" scale={2.2} />
          </span>
          <div className="about-hero-text">
            <div className="about-hero-name">
              <span>TreeAgent</span>
              <span className="badge is-neutral set-mono">tree</span>
              <span className={`${statusCls} set-mono`}>v{current}</span>
            </div>
            <div className="about-hero-tagline">World is a Tree.</div>
            <p className="about-hero-desc">
              自托管、浏览器里的编码智能体工作台：Branch → Thread → SubThread 分层委派，Go 后端内嵌 React
              前端，单二进制即可本地或服务器上运行。
            </p>
          </div>
        </div>
      </section>

      <section className="set-section" aria-label="版本信息">
        <div className="set-section-head">
          <h3 className="set-h">版本</h3>
        </div>
        <div className="set-card">
          <div className="about-kv">
            <span className="about-kv-key">当前版本</span>
            <span className="about-kv-val set-mono">{current}</span>
          </div>
          {latest && (
            <div className="about-kv">
              <span className="about-kv-key">最新版本</span>
              <span className="about-kv-val set-mono">{latest}</span>
            </div>
          )}
          {date && (
            <div className="about-kv">
              <span className="about-kv-key">发布时间</span>
              <span className="about-kv-val set-mono">{date}</span>
            </div>
          )}
          <div className="about-kv">
            <span className="about-kv-key">更新状态</span>
            <span className="about-kv-val">{status}</span>
          </div>
          {(info?.releaseName || info?.releaseBody) && (
            <div className="set-fetch">
              {info.releaseName && <div className="set-id">{info.releaseName}</div>}
              {info.releaseBody && <pre className="about-notes">{info.releaseBody}</pre>}
              {info.releaseURL && (
                <div className="set-row">
                  <a className="btn-ghost" href={info.releaseURL} target="_blank" rel="noopener noreferrer" style={{ textDecoration: "none" }}>
                    查看完整发布说明
                  </a>
                </div>
              )}
            </div>
          )}
        </div>
      </section>

      <section className="set-section" aria-label="相关链接">
        <div className="set-section-head">
          <h3 className="set-h">链接</h3>
        </div>
        <div className="about-links">
          {LINKS.map((l) => (
            <a key={l.label} className="about-link" href={l.href} target="_blank" rel="noopener noreferrer">
              <span className="about-link-title">{l.label}</span>
              <span className="about-link-desc">{l.desc}</span>
            </a>
          ))}
        </div>
      </section>

      <section className="set-section" aria-label="技术栈">
        <div className="set-section-head">
          <h3 className="set-h">技术栈</h3>
        </div>
        <div className="set-card">
          {STACK.map((s) => (
            <div className="about-kv" key={s.k}>
              <span className="about-kv-key">{s.k}</span>
              <span className="about-kv-val">{s.v}</span>
            </div>
          ))}
        </div>
      </section>
    </>
  );
}
