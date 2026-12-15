import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { getGitDiff, toErrorMessage } from "../api/client";
import { log } from "../log";
import type { GitDiffInfo } from "../types";

// 工作区改动（主视图「改动」Tab）：未暂存 + 已暂存统一 diff 按文件折叠，未跟踪只列路径。
// 打开即拉一次，留在该 Tab 时 8s 跟进（页面隐藏不拉），手点刷新即时。

export type DiffLineKind = "hunk" | "add" | "del" | "ctx" | "plain";
export interface DiffLine {
  kind: DiffLineKind;
  text: string;
}
export interface DiffFile {
  path: string;
  lines: DiffLine[];
  additions: number;
  deletions: number;
}

// `diff --git a/x b/x`：路径含空格/非 ASCII 时 git 会加引号并转义，两种形态都认。
const QUOTED_HEAD = /^diff --git "a\/(.+)" "b\/(.+)"$/;
const PLAIN_HEAD = /^diff --git a\/(.+) b\/(.+)$/;

// 头信息已折进文件标题（index/文件模式/重命名），不重复渲染；---/+++ 同理跳过。
const META_PREFIXES = [
  "index ",
  "new file mode ",
  "deleted file mode ",
  "old mode ",
  "new mode ",
  "similarity index ",
  "dissimilarity index ",
  "rename from ",
  "rename to ",
  "copy from ",
  "copy to ",
  "--- ",
  "+++ ",
];

export function parseUnifiedDiff(text: string): DiffFile[] {
  const src = text.trim();
  if (src === "") return [];
  const files: DiffFile[] = [];
  let cur: DiffFile | null = null;
  for (const line of src.split("\n")) {
    if (line.startsWith("diff --git ")) {
      const m = QUOTED_HEAD.exec(line) ?? PLAIN_HEAD.exec(line);
      const path = m ? m[2] || m[1] : line.slice("diff --git ".length);
      cur = { path, lines: [], additions: 0, deletions: 0 };
      files.push(cur);
      continue;
    }
    if (!cur) continue;
    if (line.startsWith("@@")) {
      cur.lines.push({ kind: "hunk", text: line });
      continue;
    }
    if (META_PREFIXES.some((p) => line.startsWith(p))) continue;
    if (line.startsWith("+")) {
      cur.additions++;
      cur.lines.push({ kind: "add", text: line.slice(1) });
      continue;
    }
    if (line.startsWith("-")) {
      cur.deletions++;
      cur.lines.push({ kind: "del", text: line.slice(1) });
      continue;
    }
    if (line.startsWith(" ")) {
      cur.lines.push({ kind: "ctx", text: line.slice(1) });
      continue;
    }
    cur.lines.push({ kind: "plain", text: line });
  }
  return files;
}

function DiffLines({ lines }: { lines: DiffLine[] }) {
  return (
    <div className="diff" tabIndex={0} role="region" aria-label="代码差异">
      {lines.map((l, i) => (
        <div key={i} className={`diff-${l.kind}`}>
          {l.text || " "}
        </div>
      ))}
    </div>
  );
}

// 单文件默认展开阈值：内滚窗高 460px 约能看 20 行，超 300 行已是十余屏全文，
// 全量进 DOM 只增加渲染/滚动成本，点标题即可展开；常规文件（<300 行）行为不变。
const DIFF_FILE_EXPAND_LINE_LIMIT = 300;

function DiffFileCard({ file }: { file: DiffFile }) {
  const [open, setOpen] = useState(() => file.lines.length <= DIFF_FILE_EXPAND_LINE_LIMIT);
  return (
    <div className="gitdiff-file">
      <button
        className="gitdiff-file-head"
        onClick={() => setOpen((o) => !o)}
        title={open ? "折叠该文件" : "展开该文件"}
      >
        <span className="toolrun-chev">{open ? "⌄" : "›"}</span>
        <code className="gitdiff-file-path" title={file.path}>{file.path}</code>
        <span className="gitdiff-file-stat">
          <span className="git-add">+{file.additions}</span>
          <span className="git-del">−{file.deletions}</span>
        </span>
      </button>
      {open &&
        (file.lines.length > 0 ? (
          <DiffLines lines={file.lines} />
        ) : (
          <div className="gitdiff-plain-note">（无文本差异，可能是二进制或仅文件模式变更）</div>
        ))}
    </div>
  );
}

function DiffSection({ title, files }: { title: string; files: DiffFile[] }) {
  if (files.length === 0) return null;
  return (
    <section className="gitdiff-section">
      <div className="gitdiff-section-title">
        {title} · {files.length} 个文件
      </div>
      {files.map((f, i) => (
        <DiffFileCard key={`${f.path}#${i}`} file={f} />
      ))}
    </section>
  );
}

export default function GitDiffView({ threadId }: { threadId: string }) {
  const [data, setData] = useState<GitDiffInfo | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  // 竞态闸：切 Thread/刷新时旧请求晚到不覆盖新结果。
  const seqRef = useRef(0);

  const load = useCallback(
    (spinning: boolean) => {
      const seq = ++seqRef.current;
      if (spinning) setLoading(true);
      getGitDiff(threadId)
        .then((d) => {
          if (seq !== seqRef.current) return;
          setData(d);
          setError("");
        })
        .catch((e) => {
          if (seq !== seqRef.current) return;
          log.warn("git_diff.load_failed", "Git diff 加载失败 thread=" + threadId, e);
          setError(toErrorMessage(e));
        })
        .finally(() => {
          if (seq === seqRef.current && spinning) setLoading(false);
        });
    },
    [threadId],
  );

  useEffect(() => {
    // 首拉直接发请求、只在回调里落状态（load(false) 本身不同步 setState 时不算违规，
    // 但 oxlint 静态追不到 spinning=false 分支，故这里直发并与 load 共用 seq 闸）。
    const seq = ++seqRef.current;
    getGitDiff(threadId)
      .then((d) => {
        if (seq !== seqRef.current) return;
        setData(d);
        setError("");
      })
      .catch((e) => {
        if (seq !== seqRef.current) return;
        log.warn("git_diff.load_failed", "Git diff 加载失败 thread=" + threadId, e);
        setError(toErrorMessage(e));
      });
    const timer = window.setInterval(() => {
      if (!document.hidden) load(false);
    }, 8000);
    return () => window.clearInterval(timer);
  }, [load, threadId]);

  const unstagedFiles = useMemo(() => parseUnifiedDiff(data?.unstaged ?? ""), [data?.unstaged]);
  const stagedFiles = useMemo(() => parseUnifiedDiff(data?.staged ?? ""), [data?.staged]);
  const totals = useMemo(() => {
    let additions = 0;
    let deletions = 0;
    for (const f of [...unstagedFiles, ...stagedFiles]) {
      additions += f.additions;
      deletions += f.deletions;
    }
    return { additions, deletions };
  }, [unstagedFiles, stagedFiles]);

  const empty =
    !!data &&
    data.isGit &&
    unstagedFiles.length === 0 &&
    stagedFiles.length === 0 &&
    data.untracked.length === 0;

  return (
    <div className="gitdiff">
      <div className="gitdiff-head">
        {data?.isGit && (
          <>
            <span className="gitdiff-branch">{data.branch || "detached"}</span>
            <span className="gitdiff-sum">
              <span className="git-add">+{totals.additions}</span>
              <span className="git-del">−{totals.deletions}</span>
            </span>
          </>
        )}
        <button className="link gitdiff-refresh" onClick={() => load(true)} disabled={loading}>
          {loading ? "刷新中…" : "刷新"}
        </button>
      </div>

      {error !== "" && <div className="gitdiff-error">{error}</div>}
      {!data && error === "" && <div className="stream-empty">读取改动…</div>}
      {data && !data.isGit && (
        <div className="stream-empty">当前工作区不是 git 仓库，没有 diff 可看</div>
      )}
      {empty && <div className="stream-empty">工作区干净，没有未提交的改动</div>}

      <DiffSection title="未暂存" files={unstagedFiles} />
      <DiffSection title="已暂存" files={stagedFiles} />

      {data && data.untracked.length > 0 && (
        <section className="gitdiff-section">
          <div className="gitdiff-section-title">未跟踪 · {data.untracked.length} 个文件</div>
          <div className="gitdiff-untracked">
            {data.untracked.map((p) => (
              <div key={p} className="gitdiff-untracked-row">
                <span className="gitdiff-q">?</span>
                <code>{p}</code>
              </div>
            ))}
          </div>
        </section>
      )}

      {data?.truncated && (
        <div className="gitdiff-note">改动过大，已截断显示（单侧上限 512KB / 未跟踪 500 条）</div>
      )}
    </div>
  );
}
