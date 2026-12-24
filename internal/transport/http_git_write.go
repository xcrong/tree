package transport

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// gitActionDTO 是 pull/push 写操作的回包：ok + 简短中文 + 拉取后的最新一眼状态。
type gitActionDTO struct {
	OK      bool          `json:"ok"`
	Message string        `json:"message"`
	Git     *gitStatusDTO `json:"git,omitempty"`
}

// git 写互斥：粒度 per-workdir（gitPathState.writing），防连点/多端并发 pull/push 互踩。
// tryAcquireGitWrite 抢占 dir 写槽（用户写操作）：已有人在跑立刻回 false（调用方回 409），不阻塞。
func tryAcquireGitWrite(dir string) bool {
	return tryAcquireGitWriteKind(dir, gitWriteUserOp)
}

// tryAcquireGitWriteKind 按持有者类型抢写槽：同一时刻只允许一个持有者。
func tryAcquireGitWriteKind(dir string, kind gitWriteKind) bool {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	st := gitStateFor(dir)
	if st.writing {
		return false
	}
	st.writing = true
	st.writeKind = kind
	return true
}

// gitWriteBusyMessage 是抢不到写槽时给前端的文案：持有者是后台 fetch 时说清是同步在跑，
// 别让用户以为自己「上一次操作」没结束。
func gitWriteBusyMessage(dir string) string {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	if st, ok := gitStates[dir]; ok && st.writeKind == gitWriteBgFetch {
		return "后台同步中，请稍后重试"
	}
	return "该工作区上一次 git 操作仍在进行，请稍后再试"
}

// releaseGitWrite 释放 dir 写槽：成败都要调（defer）。
func releaseGitWrite(dir string) {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	if st, ok := gitStates[dir]; ok {
		st.writing = false
		st.writeKind = gitWriteNone
	}
}

// gitWriteAction 是 pull/push 共用骨架：定位 workdir → 一眼状态预检（非仓/detached/
// push 无 upstream）→ per-path 写锁 → 执行 → 清缓存回最新状态。kind 为 "pull"|"push"。
func (s *Server) gitWriteAction(w http.ResponseWriter, r *http.Request, kind string) {
	id := r.PathValue("id")
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	verb, failVerb, okMsg := "拉取", "拉取失败", "已拉取（快进）"
	args := []string{"pull", "--ff-only"}
	if kind == "push" {
		verb, failVerb, okMsg = "推送", "推送失败", "已推送"
		args = []string{"push"}
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作区路径为空，无法%s", verb))
		return
	}
	st := collectGitStatus(r.Context(), dir)
	if !st.IsGit {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前工作区不是 git 仓库，无法%s", verb))
		return
	}
	if st.detached() {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前处于 detached HEAD，无法%s", verb))
		return
	}
	// push 只看 DTO 已收集的 upstream（collect 与旧二次 rev-parse 同命令）：未设时目标不明，
	// 直接 400 指回终端设 -u，不替用户猜；检查须在抢写锁之前（与旧序一致）。
	if kind == "push" && st.Upstream == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前分支未设置 upstream，请先在终端 git push -u origin <分支>"))
		return
	}
	if !tryAcquireGitWrite(dir) {
		writeErr(w, r, http.StatusConflict, fmt.Errorf("%s", gitWriteBusyMessage(dir)))
		return
	}
	defer releaseGitWrite(dir)
	// 拿到写槽即表示写操作开始：之后与请求上下文解耦（见 gitWriteContext），
	// 写后状态刷新也走同一 ctx（否则缓存会被已取消的请求写成 IsGit=false）。
	writeCtx := gitWriteContext(r.Context())
	if _, err := runGitWrite(writeCtx, dir, args...); err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("%s：%s", failVerb, err.Error()))
		return
	}
	clearGitCache(dir)
	fresh := collectGitStatus(writeCtx, dir)
	setGitCache(dir, fresh)
	writeJSON(w, http.StatusOK, gitActionDTO{OK: true, Message: okMsg, Git: &fresh})
}

// gitPull 拉取快进：POST /api/threads/{id}/git/pull，只做 pull --ff-only（绝不产生 merge commit）。
func (s *Server) gitPull(w http.ResponseWriter, r *http.Request) {
	s.gitWriteAction(w, r, "pull")
}

// gitPush 推送：POST /api/threads/{id}/git/push，只做 push（绝不 --force/--force-with-lease）。
func (s *Server) gitPush(w http.ResponseWriter, r *http.Request) {
	s.gitWriteAction(w, r, "push")
}

// ---------- 写接口 ----------

// gitViewWrite 是 Git 视图写接口的统一骨架：定位工作区（thread 不存在 404、空/非仓 400）
// → 抢写槽（409）→ 执行 fn（失败 400 带中文原因）→ 清底栏一眼状态缓存 → {ok:true}。
// 写槽粒度 per-workdir，成败都要释放（defer）。
func (s *Server) gitViewWrite(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, dir string) error) {
	dir, err := s.resolveThreadWorkdir(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作区路径为空，无法执行 git 操作"))
		return
	}
	if !gitIsRepo(r.Context(), dir) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前工作区不是 git 仓库，无法执行 git 操作"))
		return
	}
	if !tryAcquireGitWrite(dir) {
		writeErr(w, r, http.StatusConflict, fmt.Errorf("%s", gitWriteBusyMessage(dir)))
		return
	}
	defer releaseGitWrite(dir)
	// 写操作已开始：fn 拿到的 ctx 与请求取消解耦（见 gitWriteContext）；
	// 上面的只读预检（gitIsRepo）仍用 r.Context，用户切走就该停。
	err = fn(gitWriteContext(r.Context()), dir)
	// 失败也可能已经动了索引（如 apply 部分成功），一律清缓存让下一次读重新采集。
	clearGitCache(dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// gitPathsReq 是 stage/unstage/discard 共用的请求体：一批仓内相对路径。
type gitPathsReq struct {
	Paths []string `json:"paths"`
}

// decodeGitPaths 解 {paths} 并逐条校验：路径会进 `-- <paths...>`，越界/带控制字符的一律拒。
func decodeGitPaths(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var req gitPathsReq
	if !decodeBody(w, r, &req) {
		return nil, false
	}
	for _, p := range req.Paths {
		if err := validateRepoRelPath(p); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return nil, false
		}
	}
	return req.Paths, true
}

// gitStage 暂存：POST /git/stage {paths} → git add -A -- <paths...>（空列表是空操作）。
func (s *Server) gitStage(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if len(paths) == 0 {
			return nil
		}
		_, err := runGitWrite(ctx, dir, append([]string{"add", "-A", "--"}, paths...)...)
		return gitWriteFail(err, "暂存失败")
	})
}

// gitUnstage 取消暂存：POST /git/unstage {paths}。
// 有 HEAD 走 restore --staged，无 HEAD（新仓还没有基线）退回 git rm --cached。
func (s *Server) gitUnstage(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if len(paths) == 0 {
			return nil
		}
		args := []string{"rm", "--cached", "-r", "--"}
		if _, herr := runGit(ctx, dir, "rev-parse", "--verify", "HEAD"); herr == nil {
			args = []string{"restore", "--staged", "--"}
		}
		_, err := runGitWrite(ctx, dir, append(args, paths...)...)
		return gitWriteFail(err, "取消暂存失败")
	})
}

// gitDiscard 丢弃工作区修改：POST /git/discard {paths}（索引里的内容不动）。
// 混合批次（已跟踪 + 未跟踪）下批量 restore 会因未跟踪路径整体失败，因此逐路径处理：
// 先 restore --worktree，失败回退 clean -f -d 删未跟踪文件，都失败回 restore 的原错误。
func (s *Server) gitDiscard(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		for _, p := range paths {
			_, restoreErr := runGitWrite(ctx, dir, "restore", "--worktree", "--", p)
			if restoreErr == nil {
				continue
			}
			// 未合并路径 restore 必然失败，clean 也删不掉（已跟踪），直接给明确提示。
			if unmerged, lerr := runGitView(ctx, dir, "ls-files", "-u", "--", p); lerr == nil && unmerged != "" {
				return fmt.Errorf("冲突文件不支持直接丢弃，请先解决冲突")
			}
			if _, cleanErr := runGitWrite(ctx, dir, "clean", "-f", "-d", "--", p); cleanErr != nil {
				return gitWriteFail(restoreErr, "丢弃修改失败")
			}
			// clean 不带 -x 不会删被忽略的文件；仍存在就如实报错，不再手工 os.RemoveAll：
			// 那会跳过校验删掉 .git、被忽略文件，或跟随软链删掉仓外文件。
			if _, statErr := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); statErr == nil {
				return fmt.Errorf("丢弃修改失败：无法删除 %s", p)
			}
		}
		return nil
	})
}

// gitHunkReq 是 Hunk 级暂存/取消暂存的请求体：staged 选哪一侧的 diff，index 是 0 起的 hunk 序号。
type gitHunkReq struct {
	Path   string `json:"path"`
	Orig   string `json:"orig"`
	Staged bool   `json:"staged"`
	Index  int    `json:"index"`
}

// gitHunk 按 Hunk 暂存/取消暂存：POST /git/hunk。
// 取对应侧该文件的 diff 原文，切出 header + 第 index 个 hunk，走 git apply --cached --recount
// （staged=true 时加 --reverse 把已暂存的 hunk 反向退回工作区），patch 从 stdin 喂进去。
func (s *Server) gitHunk(w http.ResponseWriter, r *http.Request) {
	var req gitHunkReq
	if !decodeBody(w, r, &req) {
		return
	}
	if err := validateRepoRelPath(req.Path); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	if req.Orig != "" {
		if err := validateRepoRelPath(req.Orig); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		untracked, conflict := gitFilePathState(ctx, dir, req.Path)
		if untracked || conflict {
			return fmt.Errorf("未跟踪文件和冲突文件暂不支持 Hunk 操作")
		}
		if req.Staged && req.Orig != "" {
			// 已暂存重命名的 --cached diff 头带 rename from/to：反向 apply 会把整条重命名
			// 一起回滚（索引里新旧路径错位），这种文件只能整文件取消暂存。
			return fmt.Errorf("重命名文件不支持按 Hunk 取消暂存")
		}
		out, truncated, err := runGitViewRaw(ctx, dir, gitViewDiffMaxBytes, gitDiffArgs(req.Path, req.Orig, req.Staged)...)
		if err != nil {
			return fmt.Errorf("读取差异失败：%s", err.Error())
		}
		if truncated {
			return fmt.Errorf("差异内容超过 %d 字节，无法按 Hunk 操作", gitViewDiffMaxBytes)
		}
		patch, ok := selectHunkPatch(out, req.Index)
		if !ok {
			return fmt.Errorf("找不到第 %d 个 Diff Hunk", req.Index+1)
		}
		args := []string{"apply", "--cached", "--recount"}
		if req.Staged {
			args = append(args, "--reverse")
		}
		return gitWriteFail(runGitWriteInput(ctx, dir, patch, args...), "Hunk 操作失败")
	})
}

// gitConflictReq 是冲突解决请求体：resolution ∈ ours|theirs|mark。
type gitConflictReq struct {
	Path       string `json:"path"`
	Resolution string `json:"resolution"`
}

// gitConflict 解决冲突：POST /git/conflict。
// ours/theirs 先 checkout 对应版本，三种模式最后都 git add（mark 只把带冲突标记的内容标为已解决）。
func (s *Server) gitConflict(w http.ResponseWriter, r *http.Request) {
	var req gitConflictReq
	if !decodeBody(w, r, &req) {
		return
	}
	// 空路径与 "." 都不是可解决的冲突路径（照 crossh）。
	if req.Path == "." || validateRepoRelPath(req.Path) != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("冲突路径无效"))
		return
	}
	side := ""
	switch req.Resolution {
	case "ours":
		side = "--ours"
	case "theirs":
		side = "--theirs"
	case "mark":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("冲突解决方式无效"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if side != "" {
			if _, err := runGitWrite(ctx, dir, "checkout", side, "--", req.Path); err != nil {
				return gitWriteFail(err, "解决冲突失败")
			}
		}
		if _, err := runGitWrite(ctx, dir, "add", "--", req.Path); err != nil {
			return gitWriteFail(err, "解决冲突失败")
		}
		return nil
	})
}

// gitCommitReq 是提交请求体。
type gitCommitReq struct {
	Message string `json:"message"`
}

// gitCommit 提交暂存区：POST /git/commit {message}。message trim 后为空直接 400。
func (s *Server) gitCommit(w http.ResponseWriter, r *http.Request) {
	var req gitCommitReq
	if !decodeBody(w, r, &req) {
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("提交信息不能为空"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		_, err := runGitWrite(ctx, dir, "commit", "-m", msg)
		return gitWriteFail(err, "提交失败")
	})
}
