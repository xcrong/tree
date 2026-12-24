// 关于区块：产品名、字标与当前版本只读展示，外链仓库 / Releases / 文档。
// 版本走 api/client 的 fetchVersion(false)（读后端缓存）；离线或 updater 不可用时静默保持 "—"。
import { useEffect, useState } from "react";
import { fetchVersion } from "../../api/client";
import PixelTree from "../PixelTree";

const LINKS = [
  { label: "仓库", href: "https://github.com/xcrong/tree" },
  { label: "Releases", href: "https://github.com/xcrong/tree/releases" },
  { label: "文档", href: "https://github.com/xcrong/tree#readme" },
  { label: "License", href: "https://github.com/xcrong/tree/blob/main/LICENSE" },
];

export default function AboutSection() {
  const [currentVersion, setCurrentVersion] = useState("—");
  useEffect(() => {
    let alive = true;
    fetchVersion(false)
      .then((v) => {
        if (alive && v.currentVersion) setCurrentVersion(v.currentVersion);
      })
      .catch(() => {
        // 离线或 updater 不可用时保持 "—"，不报错不刷屏
      });
    return () => {
      alive = false;
    };
  }, []);

  return (
    <section className="set-section" aria-label="关于 TreeAgent">
      <div className="set-section-head">
        <h3 className="set-h">关于 TreeAgent</h3>
      </div>
      <div className="set-card">
        <div className="set-card-head">
          <span className="brand-mark" aria-hidden="true">
            <PixelTree kind="oak" scale={1.5} />
          </span>
          <span className="set-id">TreeAgent</span>
          <span className="set-meta set-mono">tree</span>
        </div>
        <div className="set-card-head">
          <span className="set-note">当前版本</span>
          <span className="set-mono">{currentVersion}</span>
        </div>
        <div className="set-row">
          {LINKS.map((l) => (
            <a
              key={l.label}
              className="btn-ghost"
              href={l.href}
              target="_blank"
              rel="noopener noreferrer"
              style={{ textDecoration: "none" }}
            >
              {l.label}
            </a>
          ))}
        </div>
      </div>
    </section>
  );
}
