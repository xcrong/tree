import type { GitStatusInfo } from "../types";

// 主视图 Tab：中央区顶部一行，只切中央内容，不动侧栏/底栏。
// Thread=对话单文档；改动=选中会话工作区的未提交 diff（git-status 徽标常驻）；终端=工作区 shell。
export type MainView = "thread" | "diff" | "terminal";

const TABS: { id: MainView; label: string }[] = [
  { id: "thread", label: "Thread" },
  { id: "diff", label: "改动" },
  { id: "terminal", label: "终端" },
];

export default function MainTabs({
  view,
  onChange,
  git,
}: {
  view: MainView;
  onChange: (v: MainView) => void;
  git: GitStatusInfo | null;
}) {
  const dirty = !!git?.isGit && !!git.dirty;
  const ins = git?.insertions ?? 0;
  const del = git?.deletions ?? 0;
  const untracked = git?.untracked ?? 0;
  return (
    <nav className="main-tabs" role="tablist" aria-label="主视图">
      {TABS.map((t) => (
        <button
          key={t.id}
          role="tab"
          aria-selected={view === t.id}
          className={`main-tab${view === t.id ? " is-active" : ""}`}
          onClick={() => onChange(t.id)}
        >
          {t.label}
          {t.id === "diff" && dirty && (
            <span className="main-tab-stat">
              {ins + del > 0 ? (
                <>
                  <span className="git-add">+{ins}</span>
                  <span className="git-del">−{del}</span>
                </>
              ) : (
                <span className="main-tab-untracked">?{untracked}</span>
              )}
            </span>
          )}
        </button>
      ))}
    </nav>
  );
}
