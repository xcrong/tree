package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
)

// resolveThread 按 ID 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
// 存在但懒载入失败回读错（ErrStorage → 503），不存在回 ErrNotFound（404）。
func (s *Server) resolveThread(id string) (threadDTO, error) {
	return s.resolveThreadPaged(id, nil)
}

// resolveThreadPaged 同 resolveThread，但消息只下发分页窗口（pageOf 按全量消息算窗口；nil=全量）。
func (s *Server) resolveThreadPaged(id string, pageOf func([]domain.Message) messagePage) (threadDTO, error) {
	page := func(msgs []domain.Message) messagePage {
		if pageOf == nil {
			return messagePage{}
		}
		return pageOf(msgs)
	}
	t, err := s.eng.ReadThread(id)
	if err == nil {
		return toThreadPaged(t, page(t.Messages)), nil
	}
	if !errors.Is(err, apicontract.ErrNotFound) {
		return threadDTO{}, err
	}
	st, serr := s.eng.ReadSubThread(id)
	if serr == nil {
		return toSubThreadPaged(st, page(st.Messages)), nil
	}
	if !errors.Is(serr, apicontract.ErrNotFound) {
		return threadDTO{}, serr
	}
	return threadDTO{}, fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound)
}

// threadExists 判Thread存在（主/子共用 th_ 序列；upload/download 只需存在性，不走 DTO 全量转换）。
func (s *Server) threadExists(id string) bool {
	return s.eng.ThreadExists(id)
}

// dispatchByKind 按主/子分发删除/归档类动作（先主后子，与 resolveThread 同序）；
// 不存在回中文错（statusFor 映射 404，文案口径不变）。
func (s *Server) dispatchByKind(id string, onThread, onSub func(string) error) error {
	if t, ok := s.eng.GetThreadMeta(id); ok {
		return onThread(t.ID)
	}
	if sub, ok := s.eng.GetSubThreadMeta(id); ok {
		return onSub(sub.ID)
	}
	return fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound)
}

// activeThreadIDs 取未归档主 Thread 真值集：Branch.ThreadIDs 恒只挂顶层 Thread，
// includeArchived=false 由 Engine 按真实状态过滤（与侧栏活跃口径一致，不依赖前端展开）。
func (s *Server) activeThreadIDs() map[string]bool {
	active := make(map[string]bool)
	for _, t := range s.eng.ListThreads(false) {
		active[t.ID] = true
	}
	return active
}

// listBranches 列 Branch（全量含已归档，archived 字段标出；activeThreadCount 按真实状态统计）。
// 列表口径：GET /api/branches 不按 archived 过滤——活跃树与归档管理都以前端按 archived 过滤的同一份快照为准。
func (s *Server) listBranches(w http.ResponseWriter, _ *http.Request) {
	cur := s.snapshotCursor() // 先取游标再读状态（见 snapshotCursor）
	all := s.eng.ListBranches()
	active := s.activeThreadIDs()
	out := make([]branchDTO, 0, len(all))
	for _, b := range all {
		out = append(out, toBranch(b, active))
	}
	writeSnapshot(w, http.StatusOK, cur, out)
}

// createBranch 建 Branch：POST /api/branches {title?,path?}（201）。
// path 为空表示临时 Branch；非空校验 Path 非空、绝对路径、存在且是目录，否则 400。
// 只建 Branch 并落盘，不跑 loop；空标题已绑定取 path Base、未绑定取"临时 Branch"。
func (s *Server) createBranch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Path  string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	var ws []domain.Workspace
	if p := strings.TrimSpace(req.Path); p != "" {
		ws = []domain.Workspace{{Path: p}}
	}
	b, err := s.eng.CreateBranch(r.Context(), strings.TrimSpace(req.Title), ws)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	// 绑定目录建 Branch 成功才记入最近目录（临时 Branch 不记）；写失败静默。
	if len(ws) > 0 {
		recordRecentForBranch(ws[0].Path)
	}
	writeJSON(w, http.StatusCreated, toBranch(b, nil))
}

func (s *Server) getBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("branchId")
	cur := s.snapshotCursor()
	b, ok := s.eng.GetBranch(id)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Branch %s 不存在", id))
		return
	}
	writeSnapshot(w, http.StatusOK, cur, toBranch(b, s.activeThreadIDs()))
}

// removeBranch 删 Branch：DELETE /api/branches/{branchId}，级联删 Branch 下整棵子树
// （运行中整单 409，不存在 404）。
func (s *Server) removeBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("branchId")
	if _, ok := s.eng.GetBranch(id); !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Branch %s 不存在", id))
		return
	}
	if err := s.eng.DeleteBranch(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// archiveBranch 归档/取消归档 Branch：POST /api/branches/{branchId}/archive {"archived":bool}。
// 归档级联归档该 Branch 下整棵子树（允许运行中，中断语义）；取消归档只恢复 Branch 自身（threads 保持归档）。
// 不存在 404；返回 200 {}（结果经 SSE thread.archived + branch.archived 同步）。
func (s *Server) archiveBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("branchId")
	var req struct {
		Archived bool `json:"archived"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.eng.ArchiveBranch(id, req.Archived); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// listBranchThreads 列 Branch 下 Thread 摘要（含归档，前端按 status 自行隐藏）。
func (s *Server) listBranchThreads(w http.ResponseWriter, r *http.Request) {
	branchID := r.PathValue("branchId")
	cur := s.snapshotCursor()
	if _, ok := s.eng.GetBranch(branchID); !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound))
		return
	}
	out := []threadSummaryDTO{}
	for _, t := range s.eng.ListThreads(true) {
		if t.BranchID == branchID {
			out = append(out, toThreadSummary(t))
		}
	}
	for _, st := range s.eng.ListSubThreads(true) {
		if st.BranchID == branchID {
			out = append(out, toSubThreadSummary(st))
		}
	}
	writeSnapshot(w, http.StatusOK, cur, out)
}

// validateBinding 校验绑定的供应商存在性：空=继承回落跳过；
// provs 为 nil=接口未启用跳过。模型保持自由填（候选仅提示，不做白名单），
// 只拦错 ID 早 400，不落盘掩盖拼写错误。
func (s *Server) validateBinding(providerID, model string) error {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || s.provs == nil {
		return nil
	}
	for _, p := range s.provs.ListProviders() {
		if p.ID == providerID {
			return nil
		}
	}
	return fmt.Errorf("供应商 %s 不存在", providerID)
}

// modelEffortOptions 取 provider/model 档案声明的思考档位（归一去重保序）；
// provs 未启用/无该供应商/无该模型档案/未声明档位回 nil。
func (s *Server) modelEffortOptions(providerID, model string) []string {
	if s.provs == nil || providerID == "" || model == "" {
		return nil
	}
	for _, p := range s.provs.ListProviders() {
		if p.ID != providerID {
			continue
		}
		for _, mp := range p.ModelProfiles {
			if mp.ID != model {
				continue
			}
			seen := map[string]bool{}
			var out []string
			for _, lv := range mp.ThinkingOptions {
				v := domain.NormalizeEffort(lv)
				if v == "" || seen[v] {
					continue
				}
				seen[v] = true
				out = append(out, v)
			}
			return out
		}
		return nil
	}
	return nil
}

// resolveThreadEffort 显式强度口径（与前端下拉、供应商 resolveEffort 同源）：
// 模型档案声明档位时，非空强度必须命中档位（否则报错拒绝），空值=未指定，落到档案默认首项显式入库；
// 档案未声明档位时不限制（回规范化请求值，空保持空=不指定）。
func (s *Server) resolveThreadEffort(providerID, model, effort string) (string, error) {
	effort = domain.NormalizeEffort(effort)
	opts := s.modelEffortOptions(providerID, model)
	if len(opts) == 0 {
		return effort, nil
	}
	for _, o := range opts {
		if o == effort {
			return effort, nil
		}
	}
	if effort == "" {
		return opts[0], nil
	}
	return "", fmt.Errorf("思考强度 %q 不在模型 %s 的档位表 %v 内", effort, model, opts)
}

// branchThreadCreator 是「先挂 Branch 再发 thread.created」的一步建 Thread 能力：
// Engine 实现它；内存桩未实现时回落旧两步路径。
type branchThreadCreator interface {
	CreateBranchThread(branchID, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) (domain.Thread, error)
}

// createThread Branch 下建 Thread：POST /api/branches/{branchId}/threads
// {title?, providerId?, model?, thinkingEffort?}（201 全量 + X-Event-Cursor，workspaces 已作废：只随 Branch，不再单传）。
// Thread 工作区从 Branch.Workspaces 快照拷贝派生；Branch 未绑定则兜底 /tmp/tree。
// 空标题回退 DefaultThreadTitle（runLoop起手并行LLM精修）；provider 别名已作废，只认 providerId。
func (s *Server) createThread(w http.ResponseWriter, r *http.Request) {
	branchID := r.PathValue("branchId")
	br, ok := s.eng.GetBranch(branchID)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound))
		return
	}
	var req struct {
		Title          string `json:"title"`
		ProviderID     string `json:"providerId"`
		Model          string `json:"model"`
		ThinkingEffort string `json:"thinkingEffort"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if len(br.Workspaces) > 1 {
		writeErr(w, r, http.StatusInternalServerError, fmt.Errorf("Branch %s 绑定了多个文件夹", branchID))
		return
	}
	var ws []domain.Workspace
	if len(br.Workspaces) == 1 {
		ws = domain.CloneWorkspaces(br.Workspaces)
	} else {
		tmp, err := domain.EnsureTempWorkspace()
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		ws = []domain.Workspace{tmp}
	}
	providerID := strings.TrimSpace(req.ProviderID)
	model := strings.TrimSpace(req.Model)
	// 新建 Thread 缺省绑定只由设置层 [defaults.master] 决定（master 空回落全局当前选择）；
	// 底栏调整只影响当时所在 Thread，不改新 Thread 默认。
	fromMaster := false
	if s.provs != nil && providerID == "" && model == "" {
		d := s.provs.GetDefaults()
		if d.Master != nil && d.Master.Provider != "" {
			providerID = strings.TrimSpace(d.Master.Provider)
			model = strings.TrimSpace(d.Master.Model)
			if strings.TrimSpace(req.ThinkingEffort) == "" {
				req.ThinkingEffort = d.Master.ThinkingEffort
				fromMaster = true
			}
		} else if d.Provider != "" {
			providerID = strings.TrimSpace(d.Provider)
			model = strings.TrimSpace(d.Model)
		}
	}
	if err := s.validateBinding(providerID, model); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	effort, verr := domain.ValidateEffort(req.ThinkingEffort)
	if verr != nil && fromMaster {
		effort, verr = "", nil
	}
	if verr != nil {
		writeErr(w, r, http.StatusBadRequest, verr)
		return
	}
	// 显式强度：档案内档位才收，空值显式落到档案默认首项（不留隐式空值）。
	// master 强度不在目标模型档位表内时丢弃回落空输入，不因此拒绝建 Thread。
	if effort, verr = s.resolveThreadEffort(providerID, model, effort); verr != nil {
		if !fromMaster {
			writeErr(w, r, http.StatusBadRequest, verr)
			return
		}
		effort, _ = s.resolveThreadEffort(providerID, model, "")
	}
	cur := s.snapshotCursor() // 先取游标再改状态（与 forkThread 同坐标系）
	var fresh domain.Thread
	if creator, ok := s.eng.(branchThreadCreator); ok {
		var err error
		fresh, err = creator.CreateBranchThread(branchID, strings.TrimSpace(req.Title), ws, providerID, model, effort)
		if err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
	} else {
		t := s.eng.CreateThreadWithProviderEffort(r.Context(), strings.TrimSpace(req.Title), ws, providerID, model, effort)
		if err := s.eng.AttachThread(branchID, t.ID); err != nil {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		var err error
		fresh, err = s.eng.ReadThread(t.ID)
		if err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
	}
	writeSnapshot(w, http.StatusCreated, cur, toThread(fresh))
}

// forkThread 从源主 Thread 的第 messageIndex 条 user 消息分叉出新主 Thread：
// POST /api/threads/{id}/fork {messageIndex}（201 全量）。
// 新 Thread 继承该条之前的前缀消息、Branch/工作区/模型绑定，标题「🌿 源 Thread 原标题」，
// 该条 user 消息内容进输入草稿（Draft）预填编辑器，不在历史里；
// 源不存在 404，源为 SubThread / 下标越界 / 非 user 消息 400。
func (s *Server) forkThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		MessageIndex *int `json:"messageIndex"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.MessageIndex == nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("缺少 messageIndex"))
		return
	}
	cur := s.snapshotCursor() // 先取游标再改状态（与 thread.created 事件同坐标系）
	forked, err := s.eng.ForkThread(r.Context(), id, *req.MessageIndex)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeSnapshot(w, http.StatusCreated, cur, toThread(forked))
}

// getThread 取 Thread 或 SubThread（共用 th_ 序列，先主后子）。
// 消息分页（可选）：?tailRounds=N 只下发最近 N 轮；?before=<下标>&rounds=N 下发该下标之前最近 N 轮
// （向上滚动懒加载）。回包 messagesFrom/hasMoreBefore 标窗口位置，messageCount 恒全量。无参=全量。
func (s *Server) getThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	q := r.URL.Query()
	var pageOf func([]domain.Message) messagePage
	parseRounds := func(raw string) (int, bool) {
		n, err := strconv.Atoi(raw)
		return n, err == nil && n >= 1 && n <= 100
	}
	switch {
	case q.Has("tailRounds"):
		rounds, ok := parseRounds(q.Get("tailRounds"))
		if !ok {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("tailRounds 须为 1-100 的整数"))
			return
		}
		pageOf = func(msgs []domain.Message) messagePage { return tailPage(msgs, rounds) }
	case q.Has("before"):
		before, err := strconv.Atoi(q.Get("before"))
		rounds, ok := parseRounds(q.Get("rounds"))
		if err != nil || before < 0 || !ok {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("before 须为非负整数且 rounds 为 1-100 的整数"))
			return
		}
		pageOf = func(msgs []domain.Message) messagePage { return beforePage(msgs, before, rounds) }
	}
	cur := s.snapshotCursor()
	dto, err := s.resolveThreadPaged(id, pageOf)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeSnapshot(w, http.StatusOK, cur, dto)
}

// submitBlocks 是 prompt/steer 共用骨架：解 blocks（缺即 400）→ submit → {taskId}。
func (s *Server) submitBlocks(submit func(ctx context.Context, id string, blocks []BlockInput) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Blocks []BlockInput `json:"blocks"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		// 无兼容：只收有序 blocks；缺 blocks 即 400（未知键直接忽略）。
		if len(req.Blocks) == 0 {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("blocks 为空：至少一段非空文本或一个合法附件图片"))
			return
		}
		taskID, err := submit(r.Context(), id, req.Blocks)
		if err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"taskId": taskID})
	}
}

func (s *Server) prompt(w http.ResponseWriter, r *http.Request) {
	s.submitBlocks(s.eng.PromptBlocks)(w, r)
}

// steer 空挡插入：收有序 blocks（同 prompt 口径），调 eng.SteerBlocks。
// 空闲行为同 prompt（200 新 taskId）；跑中只追加落盘（200 空 taskId），当前 loop 在下一迭代边界消费，不 cancel。
// 缺 blocks 400，校验/映射口径同 prompt。
func (s *Server) steer(w http.ResponseWriter, r *http.Request) {
	s.submitBlocks(s.eng.SteerBlocks)(w, r)
}

// queue 排队：收有序 blocks（同 prompt 口径），调 eng.QueueBlocks。
// 跑中（inTurn）把提示词排进持久化 WakeQueue（200 空 taskId），当前 turn 终态后自动起新 turn 消费，不中途 steer；
// 空闲直接按 prompt 起新 turn（200 新 taskId）。跑中/空闲由后端按真实运行态分流，避免前端快照过期竞态。
// 缺 blocks 400，校验/映射口径同 prompt。
func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	s.submitBlocks(s.eng.QueueBlocks)(w, r)
}

// uploadAttachment 上传单张图片：POST /api/threads/{id}/attachments
// （multipart form，字段名 image/file 二选一兼容，filename 仅提示）。
// mime 白名单 image/png|image/jpeg|image/webp|image/gif（part 头或嗅探），单文件 5MB 拦
// （经 domain.SaveAttachment 配额口径）；成功 201 {attId,mime,size,url}。
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.threadExists(id) {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound))
		return
	}
	// multipart 开销上浮：6MB 截断，超限由尺寸口径转 400。
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	if err := r.ParseMultipartForm(6 << 20); err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("multipart 解析失败: %v", err))
		return
	}
	var fdata io.Reader
	var partCT string
	var fcloser io.Closer
	got := false
	for _, field := range []string{"image", "file"} {
		f, hdr, ferr := r.FormFile(field)
		if ferr != nil {
			continue
		}
		fdata = f
		fcloser = f
		partCT = hdr.Header.Get("Content-Type")
		got = true
		break
	}
	if !got {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("缺少图片字段（image/file 二选一）"))
		return
	}
	defer fcloser.Close()
	data, err := io.ReadAll(io.LimitReader(fdata, domain.MaxAttachmentBytes+1))
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("图片读取失败: %v", err))
		return
	}
	if len(data) == 0 {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("图片为空"))
		return
	}
	if len(data) > domain.MaxAttachmentBytes {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("Thread %s 附件过大（%d 字节，上限 %d）", id, len(data), domain.MaxAttachmentBytes))
		return
	}
	mime := normalizeImageMIME(partCT, data)
	if mime == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("附件 mime 非法 %q，仅支持 image/png,image/jpeg,image/webp,image/gif", partCT))
		return
	}
	attID, err := domain.SaveAttachment(s.eng.StoreDir(), id, mime, data)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"attId": attID, "mime": mime, "size": len(data),
		"url": "/api/threads/" + id + "/attachments/" + attID,
	})
}

// downloadAttachment 回读单张图片：GET /api/threads/{id}/attachments/{attId}。
// 按 mime 设 Content-Type，二进制直回；thread 不存在 404，attID 非法 400，
// 文件缺失 404（越权=跨 thread 读自然落空→404）。防 ../ 逃逸经 domain 包校验。
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	attID := r.PathValue("attId")
	if !s.threadExists(id) {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound))
		return
	}
	data, mime, err := domain.OpenAttachment(s.eng.StoreDir(), id, attID)
	if err != nil {
		// 缺文件（跨 thread 越权同口径）→404：按 fs.ErrNotExist 判（domain 把 os.ReadFile 的
		// 错误 %w 出来了），不看中文文案；ID 非法/mime 非法等校验错交 statusFor→400。
		if errors.Is(err, fs.ErrNotExist) {
			writeErr(w, r, http.StatusNotFound, fmt.Errorf("附件 %s 不存在", attID))
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// normalizeImageMIME 定上传 mime：part 头优先（归一 image/jpg→jpeg），
// 空或 octet-stream 则嗅探；非白名单回 "" 由调用方 400。
func normalizeImageMIME(partCT string, data []byte) string {
	ct := strings.TrimSpace(strings.SplitN(partCT, ";", 2)[0])
	ct = strings.ToLower(ct)
	if ct == "image/jpg" {
		ct = "image/jpeg"
	}
	if ct == "" || ct == "application/octet-stream" {
		sniffed := http.DetectContentType(data)
		sniffed = strings.TrimSpace(strings.SplitN(sniffed, ";", 2)[0])
		ct = strings.ToLower(sniffed)
		if ct == "image/jpg" {
			ct = "image/jpeg"
		}
	}
	switch ct {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return ct
	default:
		return ""
	}
}

func (s *Server) interrupt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.eng.Interrupt(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.dispatchByKind(id, s.eng.PauseThread, s.eng.PauseThread); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.dispatchByKind(id, s.eng.ResumeThread, s.eng.ResumeThread); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) removeThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.dispatchByKind(id, s.eng.DeleteThread, s.eng.DeleteSubThread); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) archive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Archived bool `json:"archived"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	err := s.dispatchByKind(id,
		func(tid string) error { return s.eng.ArchiveThread(tid, req.Archived) },
		func(sid string) error { return s.eng.ArchiveSubThread(sid, req.Archived) })
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// setThreadProvider 只改 Thread 显式（底栏用）：provider 为空且 model 非空 400；SubThread 400 去设置 SubThreads。
func (s *Server) setThreadProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		ProviderID     string  `json:"providerId"`
		Model          string  `json:"model"`
		ThinkingEffort *string `json:"thinkingEffort,omitempty"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	providerID := strings.TrimSpace(req.ProviderID)
	model := strings.TrimSpace(req.Model)
	if providerID == "" && model != "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("provider 为空时 model 须为空"))
		return
	}
	// 复用创建时的校验口径：只拦错 ID，模型保持自由填。
	if err := s.validateBinding(providerID, model); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	// 强度显式口径：未传=nil 不动存量；传了则先规范化校验、再按目标模型档案档位定音
	// （档案外/非法 400 且三字段原子不落盘，空值落到档案默认首项），与创建/底栏同源。
	if req.ThinkingEffort != nil {
		norm, verr := domain.ValidateEffort(*req.ThinkingEffort)
		if verr != nil {
			writeErr(w, r, http.StatusBadRequest, verr)
			return
		}
		if norm, verr = s.resolveThreadEffort(providerID, model, norm); verr != nil {
			writeErr(w, r, http.StatusBadRequest, verr)
			return
		}
		req.ThinkingEffort = &norm
	}
	// 三字段一次原子写：强度非法时 provider/model 不落盘（effort 未传=nil 不动存量）。
	if err := s.eng.SetThreadProviderWithEffort(id, providerID, model, req.ThinkingEffort); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	dto, err := s.resolveThread(id)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// rawDraftString 把请求体 draft 原值归一为落盘字符串：缺省/空/null=清除，其余原样透传。
func rawDraftString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	return string(raw)
}

// setDraft 写该 Thread 未发送输入草稿：PUT /api/threads/{id}/draft {draft: Doc|null}。
// draft 为 TipTap Doc JSON 对象，null/缺省=清除；Thread/SubThread 共用 th_ 序列。
// 存的是输入态（文本+已上传图片引用），未上传完的本地 blob 图前端不发（重载也恢复不了 File）。
// 成功回全量（含 draft），不存在 404，超限/非对象 400。
func (s *Server) setDraft(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Draft json.RawMessage `json:"draft"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	draftStr := rawDraftString(req.Draft)
	if err := s.eng.SetDraft(id, draftStr); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	dto, err := s.resolveThread(id)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}
