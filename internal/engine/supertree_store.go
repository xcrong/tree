package engine

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/textutil"
	"github.com/xcrong/tree/internal/tools"
)

// supertree_store.go：Super Tree 的长期记忆、日历提醒与事件通知。
// 落盘走状态库 super_memory / super_calendar 两桶（domain/super_store.go）；
// 无状态库（headless 单测）回落内存表，语义一致。superMu 串行化全部条目操作
// （上限校验与写入同临界区），投递 WakeQueue 前先释放，防与 e.mu 嵌套。

const (
	// 记忆硬上限：超限响亮拒绝（模型须先 forget 旧条目），绝不静默淘汰。
	superMemoryMaxEntries = 200
	superMemoryMaxRunes   = 2000
	// 日历硬上限与单条文本上限。
	superCalendarMaxEntries = 100
	superCalendarMaxRunes   = 500
	// system 注入的记忆精简版：最近 N 条、总长上限（超出丢最旧并明示截断）。
	superMemoryInjectMaxEntries = 20
	superMemoryInjectMaxRunes   = 4000
	// 日历 ticker 间隔：到期投递延迟 ≤30s 对提醒语义足够，省电省锁。
	superCalendarTick = 30 * time.Second
	// 通知去重集上限（FIFO 淘汰最旧键；事件本身只投一次，淘汰只影响极端重复调用）。
	superNotifySeenMax = 256
)

// --- 记忆存取（superMu 内调用方负责串行；本组函数自带 superMu） ---

func (e *Engine) superMemoryList() ([]domain.SuperMemoryEntry, error) {
	if st := e.StateStore(); st != nil {
		return st.ListSuperMemory()
	}
	e.superMu.Lock()
	defer e.superMu.Unlock()
	return append([]domain.SuperMemoryEntry(nil), e.superMem...), nil
}

func (e *Engine) runMemorySaveTool(args map[string]any) tools.Result {
	text, err := superStringArg(args, "text")
	if err != nil {
		return superErrResult("memory_save %v", err)
	}
	text = strings.TrimSpace(text)
	if n := len([]rune(text)); n > superMemoryMaxRunes {
		return superErrResult("memory_save: text is %d chars, limit is %d; save one concise fact per call", n, superMemoryMaxRunes)
	}
	now := time.Now().UTC()
	entry := domain.SuperMemoryEntry{ID: superNewID("mem"), Text: text, CreatedAt: now, UpdatedAt: now}
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if st := e.StateStore(); st != nil {
		existing, lerr := st.ListSuperMemory()
		if lerr != nil {
			return superErrResult("memory_save failed: %v", lerr)
		}
		if len(existing) >= superMemoryMaxEntries {
			return superErrResult("memory_save: memory is full (%d entries); memory_forget stale entries first", superMemoryMaxEntries)
		}
		if perr := st.PutSuperMemory(entry); perr != nil {
			return superErrResult("memory_save failed: %v", perr)
		}
	} else {
		if len(e.superMem) >= superMemoryMaxEntries {
			return superErrResult("memory_save: memory is full (%d entries); memory_forget stale entries first", superMemoryMaxEntries)
		}
		e.superMem = append(e.superMem, entry)
	}
	return superJSONResult(map[string]any{"id": entry.ID, "saved": true})
}

func (e *Engine) runMemorySearchTool(args map[string]any) tools.Result {
	query, err := tools.StringArg(args, "query", false)
	if err != nil {
		return superErrResult("memory_search %v", err)
	}
	entries, err := e.superMemoryList()
	if err != nil {
		return superErrResult("memory_search failed: %v", err)
	}
	q := strings.ToLower(strings.TrimSpace(query))
	matched := make([]domain.SuperMemoryEntry, 0, len(entries))
	for _, en := range entries {
		if q == "" || strings.Contains(strings.ToLower(en.Text), q) {
			matched = append(matched, en)
		}
	}
	total := len(matched)
	// 最近优先回前 50 条（有界），total 明示全量命中数。
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreatedAt.After(matched[j].CreatedAt) })
	if len(matched) > 50 {
		matched = matched[:50]
	}
	items := make([]map[string]any, 0, len(matched))
	for _, en := range matched {
		items = append(items, map[string]any{
			"id": en.ID, "text": en.Text, "createdAt": en.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return superJSONResult(map[string]any{"entries": items, "total": total})
}

func (e *Engine) runMemoryForgetTool(args map[string]any) tools.Result {
	id, err := superStringArg(args, "id")
	if err != nil {
		return superErrResult("memory_forget %v (see memory_search)", err)
	}
	id = strings.TrimSpace(id)
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if st := e.StateStore(); st != nil {
		deleted, derr := st.DeleteSuperMemory(id)
		if derr != nil {
			return superErrResult("memory_forget failed: %v", derr)
		}
		if !deleted {
			return superErrResult("memory_forget: entry %s not found; use memory_search", id)
		}
	} else {
		found := false
		for i, en := range e.superMem {
			if en.ID == id {
				e.superMem = append(e.superMem[:i], e.superMem[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return superErrResult("memory_forget: entry %s not found; use memory_search", id)
		}
	}
	return superJSONResult(map[string]any{"id": id, "forgotten": true})
}

// superMemorySection 渲染注入 system 的记忆精简版（最近 N 条、总长有界，超限丢最旧）。
// 读失败只 warn 回空：记忆是增强项，不能因它打挂整轮请求。
func (e *Engine) superMemorySection() string {
	entries, err := e.superMemoryList()
	if err != nil {
		slog.Warn("Super 记忆读取失败，本轮不注入", "err", err.Error())
		return ""
	}
	if len(entries) == 0 {
		return ""
	}
	// entries 已按 CreatedAt 升序：取最近 N 条，再按总长从最旧开始丢。
	if len(entries) > superMemoryInjectMaxEntries {
		entries = entries[len(entries)-superMemoryInjectMaxEntries:]
	}
	lines := make([]string, 0, len(entries))
	total := 0
	for _, en := range entries {
		line := "- [" + en.ID + "] " + strings.Join(strings.Fields(en.Text), " ")
		lines = append(lines, line)
		total += len([]rune(line))
	}
	dropped := 0
	for total > superMemoryInjectMaxRunes && len(lines) > 1 {
		total -= len([]rune(lines[0]))
		lines = lines[1:]
		dropped++
	}
	var b strings.Builder
	b.WriteString("<memory>\nLong-term memory you saved earlier (use memory_search for the full list, memory_save/memory_forget to maintain it):\n")
	b.WriteString(strings.Join(lines, "\n"))
	if dropped > 0 {
		fmt.Fprintf(&b, "\n(%d older entries omitted here; memory_search to recall)", dropped)
	}
	b.WriteString("\n</memory>")
	return b.String()
}

// --- 日历存取与到期投递 ---

func (e *Engine) superCalendarList() ([]domain.SuperCalendarEntry, error) {
	if st := e.StateStore(); st != nil {
		return st.ListSuperCalendar()
	}
	e.superMu.Lock()
	defer e.superMu.Unlock()
	out := append([]domain.SuperCalendarEntry(nil), e.superCal...)
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (e *Engine) runCalendarAddTool(args map[string]any) tools.Result {
	atStr, err := superStringArg(args, "at")
	if err != nil {
		return superErrResult("calendar_add %v (RFC3339 with timezone)", err)
	}
	text, err := superStringArg(args, "text")
	if err != nil {
		return superErrResult("calendar_add %v", err)
	}
	repeat, err := tools.StringArg(args, "repeat", false)
	if err != nil {
		return superErrResult("calendar_add %v", err)
	}
	repeat = strings.TrimSpace(repeat)
	if repeat != "" && repeat != "daily" && repeat != "weekly" {
		return superErrResult("calendar_add: repeat must be \"\", \"daily\" or \"weekly\", got %q", repeat)
	}
	at, perr := time.Parse(time.RFC3339, strings.TrimSpace(atStr))
	if perr != nil {
		return superErrResult("calendar_add: at must be RFC3339 with timezone (e.g. 2027-01-01T09:00:00+08:00): %v", perr)
	}
	if !at.After(time.Now()) {
		return superErrResult("calendar_add: at %s is not in the future", at.Format(time.RFC3339))
	}
	text = strings.TrimSpace(text)
	if n := len([]rune(text)); n > superCalendarMaxRunes {
		return superErrResult("calendar_add: text is %d chars, limit is %d", n, superCalendarMaxRunes)
	}
	entry := domain.SuperCalendarEntry{ID: superNewID("cal"), At: at.UTC(), Text: text, Repeat: repeat}
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if st := e.StateStore(); st != nil {
		existing, lerr := st.ListSuperCalendar()
		if lerr != nil {
			return superErrResult("calendar_add failed: %v", lerr)
		}
		if len(existing) >= superCalendarMaxEntries {
			return superErrResult("calendar_add: calendar is full (%d entries); calendar_cancel stale entries first", superCalendarMaxEntries)
		}
		if perr := st.PutSuperCalendar(entry); perr != nil {
			return superErrResult("calendar_add failed: %v", perr)
		}
	} else {
		if len(e.superCal) >= superCalendarMaxEntries {
			return superErrResult("calendar_add: calendar is full (%d entries); calendar_cancel stale entries first", superCalendarMaxEntries)
		}
		e.superCal = append(e.superCal, entry)
	}
	return superJSONResult(map[string]any{
		"id": entry.ID, "at": entry.At.Format(time.RFC3339), "repeat": entry.Repeat, "scheduled": true,
	})
}

func (e *Engine) runCalendarListTool() tools.Result {
	entries, err := e.superCalendarList()
	if err != nil {
		return superErrResult("calendar_list failed: %v", err)
	}
	items := make([]map[string]any, 0, len(entries))
	for _, en := range entries {
		items = append(items, map[string]any{
			"id": en.ID, "at": en.At.UTC().Format(time.RFC3339), "text": en.Text, "repeat": en.Repeat,
		})
	}
	return superJSONResult(map[string]any{"entries": items, "total": len(entries)})
}

func (e *Engine) runCalendarCancelTool(args map[string]any) tools.Result {
	id, err := superStringArg(args, "id")
	if err != nil {
		return superErrResult("calendar_cancel %v (see calendar_list)", err)
	}
	id = strings.TrimSpace(id)
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if st := e.StateStore(); st != nil {
		deleted, derr := st.DeleteSuperCalendar(id)
		if derr != nil {
			return superErrResult("calendar_cancel failed: %v", derr)
		}
		if !deleted {
			return superErrResult("calendar_cancel: entry %s not found; use calendar_list", id)
		}
	} else {
		found := false
		for i, en := range e.superCal {
			if en.ID == id {
				e.superCal = append(e.superCal[:i], e.superCal[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return superErrResult("calendar_cancel: entry %s not found; use calendar_list", id)
		}
	}
	return superJSONResult(map[string]any{"id": id, "cancelled": true})
}

// superCalendarDue 是到期判定的单点函数（ticker/启动补投/测试共用，为将来假时钟注入留口）。
func superCalendarDue(en domain.SuperCalendarEntry, now time.Time) bool {
	return !en.At.After(now)
}

// superCalendarNext 算周期条目顺延后的下一次到期：从原 At 按周期步进到首个未来时刻
// （离线错过的多期只补投一次，不连环补投）。非周期回零值。
func superCalendarNext(en domain.SuperCalendarEntry, now time.Time) time.Time {
	var step time.Duration
	switch en.Repeat {
	case "daily":
		step = 24 * time.Hour
	case "weekly":
		step = 7 * 24 * time.Hour
	default:
		return time.Time{}
	}
	next := en.At
	for !next.After(now) {
		next = next.Add(step)
	}
	return next
}

// checkSuperCalendar 查到期条目并投递：一次性删除、周期顺延后，经 WakeQueue 投
// done 块（Args="calendar"，仿 bg exec 的 Args 分类）唤醒 Super。
// 先落盘删除/顺延再投递：崩在两者之间至多丢一条提醒，绝不重复投递。
// now 由调用方传入（ticker 传 time.Now，测试直调传固定时刻，不 sleep 猜时序）。
func (e *Engine) checkSuperCalendar(now time.Time) {
	superID := e.superThreadID()
	if superID == "" {
		return
	}
	e.superMu.Lock()
	var due []domain.SuperCalendarEntry
	if st := e.StateStore(); st != nil {
		entries, err := st.ListSuperCalendar()
		if err != nil {
			e.superMu.Unlock()
			slog.Warn("Super 日历读取失败", "err", err.Error())
			return
		}
		for _, en := range entries {
			if !superCalendarDue(en, now) {
				continue
			}
			due = append(due, en)
			if next := superCalendarNext(en, now); !next.IsZero() {
				en.At = next
				if perr := st.PutSuperCalendar(en); perr != nil {
					slog.Warn("Super 日历顺延落盘失败", "id", en.ID, "err", perr.Error())
				}
			} else if _, derr := st.DeleteSuperCalendar(en.ID); derr != nil {
				slog.Warn("Super 日历删除落盘失败", "id", en.ID, "err", derr.Error())
			}
		}
	} else {
		kept := e.superCal[:0]
		for _, en := range e.superCal {
			if !superCalendarDue(en, now) {
				kept = append(kept, en)
				continue
			}
			due = append(due, en)
			if next := superCalendarNext(en, now); !next.IsZero() {
				en.At = next
				kept = append(kept, en)
			}
		}
		e.superCal = kept
	}
	e.superMu.Unlock()
	for _, en := range due {
		text := fmt.Sprintf("[Calendar reminder due %s] %s", en.At.UTC().Format(time.RFC3339), en.Text)
		if en.Repeat != "" {
			text += fmt.Sprintf("\n(repeats %s; next occurrence already scheduled — calendar_list to review, calendar_cancel to stop)", en.Repeat)
		}
		if !e.enqueueWake(superID, domain.Block{Kind: "done", Name: en.ID, Args: "calendar", Text: text}) {
			slog.Warn("Super 日历提醒投递被丢弃", "id", en.ID, "super", superID)
		}
	}
}

// startSuperCalendar 启动日历 ticker（幂等）并立即补投一次 overdue：
// EnsureSuperThread 后调用，启动时离线期间到期的条目当场补投。
// 生命周期：stopSuperCalendar 由 CloseStateStore（serve Shutdown 路径）调用；
// 停后可再 start（SetStoreDir 换库等场景），不做一次性 sync.Once 锁死。
func (e *Engine) startSuperCalendar() {
	e.superMu.Lock()
	if e.superCalStop != nil {
		e.superMu.Unlock()
		e.checkSuperCalendar(time.Now())
		return
	}
	stop := make(chan struct{})
	e.superCalStop = stop
	e.superMu.Unlock()
	go func() {
		ticker := time.NewTicker(superCalendarTick)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				e.checkSuperCalendar(now)
			}
		}
	}()
	e.checkSuperCalendar(time.Now())
}

// stopSuperCalendar 停日历 ticker（幂等；CloseStateStore 调用）。
func (e *Engine) stopSuperCalendar() {
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if e.superCalStop != nil {
		close(e.superCalStop)
		e.superCalStop = nil
	}
}

// --- 事件通知：顶层 Thread 失败 / needsUser 时唤醒 Super ---

// superNotifyOnce 记事件键并判是否首次（有界 FIFO 淘汰，防重复投递同一事件）。
func (e *Engine) superNotifyOnce(key string) bool {
	e.superMu.Lock()
	defer e.superMu.Unlock()
	if e.superNotifySeen == nil {
		e.superNotifySeen = map[string]bool{}
	}
	if e.superNotifySeen[key] {
		return false
	}
	e.superNotifySeen[key] = true
	e.superNotifyOrder = append(e.superNotifyOrder, key)
	for len(e.superNotifyOrder) > superNotifySeenMax {
		delete(e.superNotifySeen, e.superNotifyOrder[0])
		e.superNotifyOrder = e.superNotifyOrder[1:]
	}
	return true
}

// notifySuper 投一条 done 块进 Super 的 WakeQueue（Args 分类同 bg exec 口径）。
// Super 不存在时静默丢弃：通知不隐式创建单例（创建只走 EnsureSuperThread，
// 免得普通 Thread 的失败在 headless/未装配场景里凭空拉起总管 turn）。
// 本入口供 failed/needsUser/日历提醒/成功完成使用（所有顶层 Thread 的 failed 与 needsUser 照投；
// 成功收尾只对 Super 派发出去的 Thread 经 notifySuperThreadSucceeded 投递）。
// 正文不再做统一截断：成功完成回调要带回完整最终 summary（不做 300/1000 字限制），
// 其余调用点各自已限定正文长度（failed/needsUser 300 rune、日历 500 rune）。
func (e *Engine) notifySuper(key, name, args, text string) {
	superID := e.superThreadID()
	if superID == "" || superID == name {
		return // super 自身事件不投（防自唤醒环）
	}
	if !e.superNotifyOnce(key) {
		return
	}
	if !e.enqueueWake(superID, domain.Block{Kind: "done", Name: name, Args: args, Text: text}) {
		slog.Warn("Super 事件通知投递被丢弃", "super", superID, "name", name, "args", args)
	}
}

// notifySuperThreadFailed 在顶层 Thread 终态 failed 落盘后调用（loop_run 失败出口）。
// rev 进去重键：同一 Thread 日后再次失败是新事件，照投。
// 就绪门槛内置（见 notifySuperThreadTerminal）：子单还在跑/唤醒队列未消费时本轮只是暂歇，
// 登记待补发等真正空闲再发（见 maybeNotifySuperSettled）。
func (e *Engine) notifySuperThreadFailed(threadID string, rev uint64, payload string) {
	e.notifySuperThreadTerminal(threadID, domain.StatusFailed, rev, payload, false)
}

// notifySuperNeedsUser 在 PendingAsk 落盘后调用（ask.go 挂起出口）：
// askID 进去重键，同一问题只投一次。
// 不设“本轮收工”门槛：ask_user 是 Runner 在本轮里阻塞等用户决策（e.running 仍在册），
// 不是完成/失败终点；子单在跑也不影响人现在就要拍板，推迟只会把用户决策卡死。
func (e *Engine) notifySuperNeedsUser(threadID string, pending *domain.PendingAsk) {
	if pending == nil {
		return
	}
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok || t.IsSuper() {
		e.mu.Unlock()
		return
	}
	title := t.Title
	e.mu.Unlock()
	text := fmt.Sprintf("[Thread needs user] %s (%s) is waiting on a user decision: %s\nThe user answers on that Thread's card; do not answer for them. If it stays unanswered, remind the user concisely.",
		threadID, title, textutil.TruncRunes(pending.Question, 300))
	e.notifySuper("needs_user:"+pending.ID, threadID, "thread_needs_user", text)
}

// childSubThreadBusyLocked 判 threadID 下是否还有在跑的 SubThread（调用方须持 e.mu）。
// 计数真相只认 e.running（loop 活着的登记，与 spawn 限流 checkRunningSubThreadLimitLocked 同口径）：
// 不看落盘 Status——ArchiveThread/PrepareRestart 会在 loop 未退时先翻 Status，按 Status 数会漏；
// 也不把 pending/interrupted/suspended 算 busy：它们没有 loop 在册、不会自己产出终态事件与唤醒
// （归档解封回落 pending/interrupted 的子单永不跑，算 busy 会把父的回调永久挂死）。
// 重启后待续跑的子单靠 ResumeInterrupted 先恢复 SubThread 再恢复 Thread（见 restart.go），
// 父 resumeOne 判就绪时它们已在 e.running 在册。paused 是用户手动停的，同样无 loop，不算。
func (e *Engine) childSubThreadBusyLocked(parentID string) bool {
	for _, cid := range e.childSubThreadsLocked(parentID) {
		if e.running[cid] {
			return true
		}
	}
	return false
}

// superNotifyDeferredLocked 判顶层 Thread 本轮终态是否只是暂歇、还不能向 Super 回传完成/失败回调
// （调用方须持 e.mu）：还有在跑的 SubThread（它们结束会唤醒父再跑一轮），或还有在跑的后台 job
// （job 结束 done 块会入队并唤醒本线程再跑一轮，见 bgjobs.go finishBgJobOnce），或 WakeQueue
// 还有待消费项（finalize 会续起下一轮；重启中/暂停时不启，留待恢复尾扫）——本轮都不是最后一次收尾。
// 后台 job 数用 inflightSnapshotLocked 的数与镜像口径（big 未载入时读轻头 RunningBgJobs），
// 不为判就绪去载 big。故意不含「线程自身是否在跑」：失败出口调它时本轮自身仍在 e.running 册上（由 finalize 清）。
func (e *Engine) superNotifyDeferredLocked(threadID string) bool {
	if e.childSubThreadBusyLocked(threadID) {
		return true
	}
	wakeQ, runningBg, _ := e.inflightSnapshotLocked(threadID)
	return wakeQ > 0 || runningBg > 0
}

// superNotifyReadyLocked 是「线程已真正收工」的完整判据（调用方须持 e.mu）：
// 自身不在跑（没被新 turn 抢跑起头，如子 done 唤醒/steer）且无上述待办。
func (e *Engine) superNotifyReadyLocked(threadID string) bool {
	return !e.running[threadID] && !e.superNotifyDeferredLocked(threadID)
}

// superPendingNote 是一条被推迟的 Super 终态回调记录（住 Engine.superPending，不落盘）：
// Thread 本轮终态时子单还在跑/唤醒队列未消费，记下终态类型、那一跳的 rev 与失败正文（保真），
// 等真正空闲时按原 rev 补发一次（发完即删；线程起新 turn / 归档 / 状态漂移即作废）。
// 不跨重启：重启后子单由 ResumeInterrupted 恢复，其终态会唤醒父走新一轮收尾自有回调。
type superPendingNote struct {
	status  domain.Status
	rev     uint64
	payload string
}

// deferSuperNotifyLocked 登记一条待补发回调（调用方须持 e.mu）：
// 只对需要回传的顶层 Thread 记录（succeeded 仅 Super 派发对象；failed 所有顶层 Thread），
// 其余静默丢弃（与投递入口同口径）。
func (e *Engine) deferSuperNotifyLocked(threadID string, status domain.Status, rev uint64, payload string) {
	t, ok := e.threads[threadID]
	if !ok || t.IsSuper() {
		return
	}
	if status == domain.StatusSucceeded && t.DispatchedBySuper == "" {
		return
	}
	if e.superPending == nil {
		e.superPending = map[string]superPendingNote{}
	}
	e.superPending[threadID] = superPendingNote{status: status, rev: rev, payload: payload}
}

// deliverSuperThreadSucceeded 是成功完成回调的纯投递段（就绪判定已由调用方在锁内做完）。
func (e *Engine) deliverSuperThreadSucceeded(threadID string, rev uint64, title, summary string) {
	text := fmt.Sprintf("[Thread completed] %s (%s) finished with status succeeded.", threadID, title)
	if summary != "" {
		text += "\n<threadSummary>\n" + summary + "\n</threadSummary>"
		text += "\nThe threadSummary above is this Thread's own summary — usually enough to review; only tree_read when you need evidence/details or to diagnose a failure. Use tree_send to assign follow-up work if needed, or report back to the user."
	} else {
		// 没有 summary 可看（empty 收尾/重启恢复等），仍得让 Super tree_read 看结果。
		text += "\nRead it with tree_read to review the result; tree_send to assign follow-up work if needed, or report back to the user."
	}
	e.notifySuper(fmt.Sprintf("succeeded:%s:%d", threadID, rev), threadID, "thread_succeeded", text)
}

// deliverSuperThreadFailed 是失败回调的纯投递段（就绪判定已由调用方在锁内做完）。
func (e *Engine) deliverSuperThreadFailed(threadID string, rev uint64, title, payload string) {
	text := fmt.Sprintf("[Thread failed] %s (%s) ended in failure: %s\nRead it with tree_read, then re-dispatch with a corrected brief, steer it, or escalate to the user with ask_user if a decision is needed.",
		threadID, title, textutil.TruncRunes(strings.TrimSpace(payload), 300))
	e.notifySuper(fmt.Sprintf("failed:%s:%d", threadID, rev), threadID, "thread_failed", text)
}

// notifySuperThreadTerminal 是完成/失败回调的统一入口：e.mu 内判定就绪，未就绪登记待补发，
// 就绪则按传入的终态 rev 投递一次并清掉旧的待补发记录。
// selfRunning=true 表示本轮 loop 此刻仍在 e.running 册上（失败出口在 finalize 前调），
// 只跳过「自身是否在跑」这一项判定。状态不等于此次终态（已起新 turn/归档/取消/暂停/又变了终态）
// 则这条回调作废直接返回（新终态会走自己的入口）。
func (e *Engine) notifySuperThreadTerminal(threadID string, status domain.Status, rev uint64, payload string, selfRunning bool) {
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok || t.IsSuper() {
		delete(e.superPending, threadID)
		e.mu.Unlock()
		return
	}
	if status == domain.StatusSucceeded && t.DispatchedBySuper == "" {
		e.mu.Unlock()
		return
	}
	if t.Status != status {
		// 状态已漂移（新 turn 抢跑起跑 / 归档 / 取消 / 暂停 / 又变了终态）：这条回调作废，
		// 但不动 superPending——它已被 startTurnLocked/归档/删除作废旧记录，或已登记新终态，
		// 迟到的旧调用不得误删新记录。
		e.mu.Unlock()
		return
	}
	ready := !e.superNotifyDeferredLocked(threadID) && (selfRunning || !e.running[threadID])
	if !ready {
		e.deferSuperNotifyLocked(threadID, status, rev, payload)
		e.mu.Unlock()
		return
	}
	delete(e.superPending, threadID)
	title, summary := t.Title, strings.TrimSpace(t.Summary)
	e.mu.Unlock()
	if status == domain.StatusSucceeded {
		e.deliverSuperThreadSucceeded(threadID, rev, title, summary)
		return
	}
	e.deliverSuperThreadFailed(threadID, rev, title, payload)
}

// notifySuperThreadSucceeded 在顶层 Thread 终态 succeeded 落盘后调用：
// 只对 Super 派发出去的 Thread（DispatchedBySuper 非空）回传完成通知，
// 用户自己建的 Thread 成功不打扰总管（收件箱/界面自己呈现）；Super 自身也跳过。
// rev 进去重键：同一 Thread 日后被追派再成功是新完成事件，照投；同一次完成重复调用只投一次。
// 正文随 done 块回传 Thread 的完整最终 summary（t.Summary），不做 300/1000 字截断：
// 总管收到回调即可直接读到全文，不必再靠 tree_read 的有界摘要或让 Thread 压缩重述。
func (e *Engine) notifySuperThreadSucceeded(threadID string, rev uint64) {
	e.notifySuperThreadTerminal(threadID, domain.StatusSucceeded, rev, "", false)
}

// maybeNotifySuperSettled 在线程终态落定/子单收尾后复核：只处理确实登记过的待补发记录
// （superPending），此刻已真正空闲（不在跑、无在跑子单、唤醒队列空）就按记录里那次终态的原
// rev/正文补发一次（发完即删，不因后续 rev 变动重发）。
// 覆盖「子单取消/归档/暂停这类不唤醒父」与「失败出口到 finalize 之间子单收尾」的补发窗口。
// 并发双入口（子单收尾复核 vs 自身收尾复核）可能同时发现记录可发：都在锁内删记录再投递，
// 即使两路都读到同一记录，也由 notifySuper 的 succeeded/failed:thread:rev 去重键兑住只投一条。
func (e *Engine) maybeNotifySuperSettled(threadID string) {
	e.mu.Lock()
	note, ok := e.superPending[threadID]
	if !ok || !e.superNotifyReadyLocked(threadID) {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	if note.status == domain.StatusSucceeded {
		e.notifySuperThreadSucceeded(threadID, note.rev)
		return
	}
	e.notifySuperThreadFailed(threadID, note.rev, note.payload)
}
