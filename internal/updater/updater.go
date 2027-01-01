// 包 updater 把在线更新收敛为 CLI 与桌面壳共用的核心：清单拉取、ETag 缓存、
// 下载白名单、checksums 校验、版本判定与重启收尾。
//
// 为什么按「核心 + Strategy」切分：CLI 是单二进制（release tag 内嵌 web/dist），
// 替换正在跑的裸二进制即完成更新；桌面壳产物是归档 + .app 目录，资产匹配、
// 安装替换、重启方式都不同。把这三处做成 Strategy 注入点，不必复制清单/校验/限流逻辑。
// checksums.txt 有则必须验（下载或解析失败即中止，不装未校验的产物），无则跳过。
package updater

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/version"
)

const (
	updateAlreadyMsg   = "已是最新版，无需更新"
	updateChecksumName = "checksums.txt"
	updateRestartDelay = 500 * time.Millisecond
	updateCacheTTL     = 20 * time.Minute
)

// Strategy 是第二形态（桌面壳）的扩展位：只替换选资产、安装与重启，
// 清单拉取、缓存、下载白名单、checksums 校验、版本判定与重启收尾继续共用核心。
// 为什么用零值表示 CLI：默认策略就是裸二进制原地替换，CLI 无需注入任何配置。
type Strategy struct {
	// MatchAsset 按 GOOS/GOARCH 从 release 资产中挑待下载物；nil 用 CLI 裸二进制匹配。
	MatchAsset func(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, error)
	// Install 在下载与校验通过后把 dl 安装到 exe 处；nil 用 CLI 裸二进制原地替换。
	Install func(ctx context.Context, dl, exe string, rel ReleaseInfo, asset ReleaseAsset) error
	// Restart 在安装完成后触发重启；nil 用统一交接重启 doRestart。
	// 返回 true=进程已交给新实例/正在退出（不要再回滚重启收尾）；
	// false=重启失败、进程仍存活（调用方要 abortPrepare 续跑被中断 Thread）。
	Restart func(exe string) bool
	// BackupExists 供 CheckUpdate 填 CanRollback；nil 时查裸二进制 .backup。
	BackupExists func() bool
	// Rollback 把上版备份换回；nil 时走 CLI 裸二进制回滚（exe+".backup"）。
	// 返回 apicontract.ErrNoBackup 时 transport 按哨兵回 409。
	Rollback func(exe string) error
	// ReadVersion 探测回滚后产物的版本；nil 时走 CLI 的 `exe --version`。
	ReadVersion func(exe string) string
	// DevErr 开发模式拒绝时的中文错误文案；留空用 CLI 默认文案。
	DevErr string
}

// updateOp 是 u.op 的状态：空闲 / 该操作在途 / 更新已完成、进程等待重启。
// 重启待定没有复位路径：进程重启后内存状态自然重建，且更新已落地，任何再写 exe 的动作
// 都会破坏刚装好的产物与 .backup。
type updateOp uint8

const (
	opIdle updateOp = iota
	opUpdating
	opRollingBack
	opRestartPending
)

// Updater 满足 transport.Updater 接口（结构化类型，故本包不必 import transport）：
// 内存缓存（mutex+时间戳）+ 原地替换。
type Updater struct {
	current  string
	mu       sync.Mutex
	cached   apicontract.UpdateInfo
	cachedAt time.Time
	// lastRel/lastETag 是最近一次 releases/latest 的原始回包与 ETag：再请求带
	// If-None-Match，304（GitHub 对 304 不记限流配额）直接复用 lastRel，省匿名配额。
	lastRel  ReleaseInfo
	lastETag string
	// prepareRestart 是重启前进行中工作的收尾回调（main 注入 engine.PrepareRestart）：
	// 取消在跑 loop、标 interrupted、Sync 落盘后才交接重启，交接给新进程 ResumeInterrupted 续跑。
	// nil 时退化为直接重启（单测裸建路径）。
	prepareRestart func() error
	// abortRestart 在交接重启拉起子进程失败（进程继续存活）时回滚收尾：
	// 清引擎拒收标志并续跑已中断 Thread（main 注入 engine.AbortRestart）。nil=无回滚。
	abortRestart func()
	// strategy 预留第二形态的替换点；零值保持 CLI 行为不变。
	strategy Strategy
	// handover 由 CLI 注入交接子进程上下文（后台 TA_DAEMON=1 + ta.log，前台继承终端）；
	// nil 时按前台默认交接。桌面壳走 Strategy.Restart，不读这里。
	handover func() RestartHandover
	// quit 是进程退出回调：桌面壳注入 app.Quit，CLI 交接重启注入 finish
	// （svc.Shutdown 释放端口 + 按归属删 pidfile）；nil 时 os.Exit(0)。
	quit func()
	// startFailure 由 CLI 注入：交接自检/拉起失败时把可读原因落盘 start.json，
	// 保活旧进程的同时让 ta status 能报出上次启动为何失败。
	startFailure func(reason string)

	// opMu 串行化在线更新与回滚（含成功后的「重启待定」窗口），刻意不并进 u.mu：
	// u.mu 护的是 CheckUpdate 缓存，临界区只几条赋值、且缓存查询必须随时可并发；
	// 而「操作在途」要跨越整轮下载＋安装（秒级到分钟），共锁会把只读查询堵在网络/安装后面，
	// 两类调用交叉持锁也易成环。这把锁只护 u.op/restartFailed，临界区仅判读与赋值。
	opMu sync.Mutex
	op   updateOp
	// restartFailed 记「更新已安装但自动重启没成功，进程仍停在旧代码上」：op 仍保持
	// opRestartPending（不放开写 exe）,只用来让 claimOp 给出需手动重启的提示。
	restartFailed bool

	// progMu/progress 是更新进度快照（GET /api/update/progress 读）：与 opMu 分开，
	// 下载回调高频写、前端轮询读，都只碰这一小块，不与操作串行化互相阻塞。
	progMu   sync.Mutex
	progress apicontract.UpdateProgress
	// onProgress 是进度事件出口（transport 注入，转发 SSE update.progress）；nil=只存快照不推事件。
	onProgress func(apicontract.UpdateProgress)

	// 测试注入点（替换外部依赖与环境判定，判定/替换逻辑本身不替换）：
	// New 填生产默认实现，单测按需覆盖。
	releaseAPI      string                                                                                                  // 主清单地址（默认自建 Worker，UPDATE_MANIFEST_URL 可覆盖）
	releaseFallback string                                                                                                  // 主清单失败时的回退地址（GitHub API 直连；留空不回退）
	downloadFile    func(ctx context.Context, rawURL, dir string, onProgress func(downloaded, total int64)) (string, error) // 主资产下载（带进度回调）
	downloadBytes   func(ctx context.Context, rawURL string) ([]byte, error)                                                // 小文件下载（checksums.txt）
	locateExe       func() (string, error)                                                                                  // 定位被替换二进制
	isDevExe        func(exe string) bool                                                                                   // 开发模式守卫
}

// New 组装更新器（currentVersion 传 version.Version）；留空回退编译期版本。
func New(current string) *Updater {
	if strings.TrimSpace(current) == "" {
		current = version.Version
	}
	api := strings.TrimSpace(os.Getenv(updateManifestEnv))
	if api == "" {
		api = updateManifestDefault
	}
	fallback := updateReleaseAPI
	if api == updateReleaseAPI {
		fallback = "" // 主清单已经是直连，无需回退
	}
	return &Updater{
		current:         strings.TrimSpace(current),
		releaseAPI:      api,
		releaseFallback: fallback,
		downloadFile:    downloadFile,
		downloadBytes:   downloadBytes,
		locateExe:       locateExecutable,
		isDevExe:        isDevBinary,
	}
}

// SetStrategy 注入第二形态策略；不调时保持 CLI 裸二进制行为。
func (u *Updater) SetStrategy(s Strategy) { u.strategy = s }

// SetPrepareRestart 注入重启前收尾回调（main 组装时调一次，engine.PrepareRestart）。
func (u *Updater) SetPrepareRestart(fn func() error) { u.prepareRestart = fn }

// SetAbortRestart 注入交接重启失败回滚回调（main 组装时调一次，engine.AbortRestart）。
func (u *Updater) SetAbortRestart(fn func()) { u.abortRestart = fn }

// SetRestartHandover 注入 CLI 交接子进程的宿主上下文（main 组装时调一次）。
func (u *Updater) SetRestartHandover(fn func() RestartHandover) { u.handover = fn }

// SetQuit 注入退出回调（桌面 app.Quit / CLI finish）；未注入时 os.Exit(0)。
func (u *Updater) SetQuit(fn func()) { u.quit = fn }

// SetStartFailure 注入启动失败留痕回调（main 组装时调一次）。
func (u *Updater) SetStartFailure(fn func(reason string)) { u.startFailure = fn }

// reportStartFailure 把交接失败原因交给宿主留痕；未注入时静默（日志已记）。
func (u *Updater) reportStartFailure(reason string) {
	if u.startFailure != nil {
		u.startFailure(reason)
	}
}

// quitApp 按注入回调收尾退出；未注入时直接结束进程。
func (u *Updater) quitApp() {
	if u.quit != nil {
		u.quit()
		return
	}
	os.Exit(0)
}

// abortPrepare 回滚重启收尾（仅 prepare 已执行且进程未被换掉时调）：nil 安全。
// 失败态记在 restartFailed：op 仍钉在 opRestartPending（不放开写 exe，避免破坏刚装好的产物与
// .backup），但 claimOp 的冲突文案要据此点明自动重启未成功、需手动重启进程。
// 标志在 opMu 内先落再调回调（abortRestart 可能耗时，绝不在持锁时调它）。
func (u *Updater) abortPrepare() {
	u.opMu.Lock()
	if u.op == opRestartPending {
		u.restartFailed = true
	}
	u.opMu.Unlock()
	if u.abortRestart != nil {
		u.abortRestart()
	}
}

// SetProgressListener 注入进度事件出口（transport 组装时调一次，接 SSE 总线）。
func (u *Updater) SetProgressListener(fn func(apicontract.UpdateProgress)) { u.onProgress = fn }

// setProgress 落一份进度快照（Percent 在此统一算，前端不重复推导）并推事件。
func (u *Updater) setProgress(phase, version string, downloaded, total int64, errMsg string) {
	percent := 0
	if total > 0 {
		percent = int(downloaded * 100 / total)
		if percent > 100 {
			percent = 100
		}
	}
	if phase == "done" {
		percent = 100
	}
	snap := apicontract.UpdateProgress{
		Phase: phase, Version: version, Downloaded: downloaded, Total: total,
		Percent: percent, Error: errMsg,
	}
	u.progMu.Lock()
	u.progress = snap
	u.progMu.Unlock()
	if u.onProgress != nil {
		u.onProgress(snap)
	}
}

// UpdateProgress 回当前进度快照；从未更新过回 idle。
func (u *Updater) UpdateProgress() apicontract.UpdateProgress {
	u.progMu.Lock()
	defer u.progMu.Unlock()
	if u.progress.Phase == "" {
		return apicontract.UpdateProgress{Phase: "idle"}
	}
	return u.progress
}

// CheckUpdate 查更新：非 force 读内存缓存（20 分钟）；失败先回缓存带 Warning，
// 再失败回 hasUpdate=false 带 Warning。prerelease/draft 视为无可用更新。
func (u *Updater) CheckUpdate(ctx context.Context, force bool) (apicontract.UpdateInfo, error) {
	u.mu.Lock()
	cached, cachedAt := u.cached, u.cachedAt
	fresh := !cachedAt.IsZero() && time.Since(cachedAt) < updateCacheTTL
	u.mu.Unlock()
	if !force && fresh {
		out := cached
		out.Cached = true
		return out, nil
	}
	info, err := u.fetchLatest(ctx)
	if err != nil {
		if !cachedAt.IsZero() {
			out := cached
			out.Cached = true
			out.Warning = "更新检查失败，已回退缓存：" + err.Error()
			return out, nil
		}
		return apicontract.UpdateInfo{
			CurrentVersion: u.current, HasUpdate: false,
			CanRollback: u.canRollback(), Warning: "更新检查失败：" + err.Error(),
		}, nil
	}
	u.mu.Lock()
	u.cached, u.cachedAt = info, time.Now()
	u.mu.Unlock()
	return info, nil
}

// fetchLatest 拉 releases/latest 并组装 UpdateInfo（纯网络+判定，无缓存读写）。
func (u *Updater) fetchLatest(ctx context.Context) (apicontract.UpdateInfo, error) {
	base := apicontract.UpdateInfo{CurrentVersion: u.current, CanRollback: u.canRollback()}
	rel, err := u.fetchReleaseMeta(ctx)
	if err != nil {
		base.Warning = "更新检查失败：" + err.Error()
		return base, err
	}
	base.LatestVersion = strings.TrimSpace(rel.TagName)
	base.ReleaseName = rel.Name
	base.ReleaseBody = rel.Body
	base.ReleaseURL = rel.HTMLURL
	base.PublishedAt = rel.PublishedAt
	if rel.Prerelease || rel.Draft {
		base.HasUpdate = false
		base.Warning = "远端为预发布/草稿版本，暂无可用更新"
		return base, nil
	}
	if _, err := u.matchAssetFor(rel.Assets, runtime.GOOS, runtime.GOARCH); err != nil {
		base.HasUpdate = false
		base.Warning = err.Error()
		return base, nil
	}
	base.HasUpdate = compareVersion(base.LatestVersion, u.current) > 0
	return base, nil
}

// PerformUpdate 下载对版资产并原子替换（保留 .backup）。更新决策只看本次 fetchRelease
// 拿到的 release 与当前版本直接比较，不读 CheckUpdate 缓存的 HasUpdate（最多滞后 20 分钟）：
// 仅新于当前才装，否则回 {AlreadyUpToDate:true} 由 transport 回 200（不 500）。
func (u *Updater) PerformUpdate(ctx context.Context) (result apicontract.UpdateResult, err error) {
	// 下载不绑请求 context：前端关弹窗/刷新/请求超时断开连接时，r.Context() 被取消，
	// 旧实现整轮下载随之 context canceled 失败（用户实测两次）。更新是服务端长任务，
	// 脱离请求生命周期、只受自身超时约束；进度经 UpdateProgress 可查，断开后重连能确认终态。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateDlTimeout+2*time.Minute)
	defer cancel()
	if err := u.claimOp(opUpdating); err != nil {
		return apicontract.UpdateResult{}, err
	}
	defer u.releaseOp(opUpdating) // 失败/已是最新等提前返回都释放，成功路径由 markRestartPending 接管
	// 进度终态单点收口：任何失败路径都落 failed（含原因），前端轮询能看到明确终态，
	// 不靠 POST 响应猜。成功路径在下方显式落 done。
	defer func() {
		if err != nil {
			u.progMu.Lock()
			cur := u.progress
			u.progMu.Unlock()
			u.setProgress("failed", cur.Version, cur.Downloaded, cur.Total, err.Error())
		}
	}()
	rel, err := u.fetchRelease(ctx)
	if err != nil {
		return apicontract.UpdateResult{}, fmt.Errorf("更新检查失败：%w", err)
	}
	latest := strings.TrimSpace(rel.TagName)
	var rejectMsg string
	switch {
	case rel.Prerelease || rel.Draft:
		rejectMsg = "远端为预发布/草稿版本，暂无可用更新"
	case compareVersion(latest, u.current) <= 0:
		rejectMsg = fmt.Sprintf("%s（远端 %s 不新于当前 %s）", updateAlreadyMsg, latest, u.current)
	}
	if rejectMsg != "" {
		u.setProgress("uptodate", u.current, 0, 0, "")
		u.setCache(rel, false, u.canRollback())
		return apicontract.UpdateResult{Updated: false, AlreadyUpToDate: true, Version: u.current, Message: rejectMsg}, nil
	}
	asset, err := u.matchAssetFor(rel.Assets, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return apicontract.UpdateResult{}, err
	}
	exe, err := u.locateExe()
	if err != nil {
		return apicontract.UpdateResult{}, err
	}
	if u.isDevExe(exe) {
		msg := updateDevErr
		if u.strategy.DevErr != "" {
			msg = u.strategy.DevErr
		}
		return apicontract.UpdateResult{}, fmt.Errorf("%s", msg)
	}
	dir := filepath.Dir(exe)
	u.setProgress("downloading", latest, 0, asset.Size, "")
	dl, err := u.downloadFile(ctx, asset.BrowserDownloadURL, dir, func(downloaded, total int64) {
		if total <= 0 {
			total = asset.Size // 响应无 Content-Length 时用清单 size 兜底算百分比
		}
		u.setProgress("downloading", latest, downloaded, total, "")
	})
	if err != nil {
		return apicontract.UpdateResult{}, err
	}
	defer os.Remove(dl) // 成功路径 rename 后文件已不在，失败路径清残留
	u.setProgress("verifying", latest, asset.Size, asset.Size, "")
	// 三态：present=false 才允许跳过校验；下载/解析失败直接中止，不得 fail-open。
	sums, present, err := u.fetchChecksums(ctx, rel)
	if err != nil {
		return apicontract.UpdateResult{}, err
	}
	if present {
		if err := verifyChecksum(dl, sums, asset.Name); err != nil {
			return apicontract.UpdateResult{}, err
		}
	}
	u.setProgress("installing", latest, asset.Size, asset.Size, "")
	if u.strategy.Install != nil {
		if err := u.strategy.Install(ctx, dl, exe, rel, asset); err != nil {
			return apicontract.UpdateResult{}, err
		}
	} else if err := installBinary(dl, exe); err != nil {
		return apicontract.UpdateResult{}, err
	}
	// 成功保留 .backup 供回滚；缓存版本号口径与实际安装一致（本次 rel.TagName）
	u.setCache(rel, false, true)
	u.setProgress("done", latest, asset.Size, asset.Size, "")
	u.markRestartPending()
	return apicontract.UpdateResult{
		Updated: true, Version: latest,
		Message: "更新成功，正在重启",
	}, nil
}

// Rollback 把上版备份原子换回（当前 exe 可丢弃不保留，避免链式混乱）。
// 桌面形态经 Strategy.Rollback / ReadVersion 注入；无 .backup 包 apicontract.ErrNoBackup，
// transport 按哨兵判 409。
func (u *Updater) Rollback(_ context.Context) (apicontract.UpdateResult, error) {
	if err := u.claimOp(opRollingBack); err != nil {
		return apicontract.UpdateResult{}, err
	}
	defer u.releaseOp(opRollingBack)
	exe, err := u.locateExe()
	if err != nil {
		return apicontract.UpdateResult{}, err
	}
	if u.strategy.Rollback != nil {
		if err := u.strategy.Rollback(exe); err != nil {
			return apicontract.UpdateResult{}, err
		}
	} else {
		backup := exe + updateBackupSuffix
		if _, err := os.Stat(backup); err != nil {
			return apicontract.UpdateResult{}, fmt.Errorf("%w", apicontract.ErrNoBackup)
		}
		if runtime.GOOS == "windows" {
			// Windows rename 不覆盖已存在目标，先删当前 exe。
			if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
				return apicontract.UpdateResult{}, fmt.Errorf("回滚清理当前二进制失败: %w", err)
			}
		}
		if err := os.Rename(backup, exe); err != nil {
			return apicontract.UpdateResult{}, fmt.Errorf("回滚替换失败: %w", err)
		}
		_ = os.Chmod(exe, 0o755)
	}
	u.markRestartPending()
	return apicontract.UpdateResult{
		Updated: true, Version: u.readVersion(exe), Message: "已回滚到上版，正在重启",
	}, nil
}

// claimOp 抢占串行槽：已有更新/回滚在途、或更新已完成待重启，一律立刻拒绝并不做任何
// 下载/安装——并发两轮下载会互相覆盖 exe 与 .backup，甚至一边替换一边校验。
// 错误包 apicontract.ErrConflict 交给 transport.statusFor 转 409；文案点明「哪种在途」，
// 用户才知道该等更新还是等回滚（只说「忙」无从判断）。
func (u *Updater) claimOp(next updateOp) error {
	u.opMu.Lock()
	defer u.opMu.Unlock()
	switch u.op {
	case opUpdating:
		return fmt.Errorf("在线更新正在进行中，请稍候：%w", apicontract.ErrConflict)
	case opRollingBack:
		return fmt.Errorf("回滚正在进行中，请稍候：%w", apicontract.ErrConflict)
	case opRestartPending:
		// transport 写完 200 才 ScheduleRestart（延迟 500ms 交接）：这段窗口内放行第二发，
		// 会让即将被替换的进程再跑一轮下载/安装，装好的产物与 .backup 都可能被改坏。
		if u.restartFailed {
			return fmt.Errorf("更新已完成，但自动重启未成功，请手动重启进程后使用新版本：%w", apicontract.ErrConflict)
		}
		return fmt.Errorf("更新已完成，正在等待重启：%w", apicontract.ErrConflict)
	}
	u.op = next
	return nil
}

// releaseOp 只清自己持有的那一种在途态，不抹掉「重启待定」：成功路径先 markRestartPending，
// 随后 defer 无条件执行，若这里一律置空闲就会把刚置上的待重启状态吃掉。
func (u *Updater) releaseOp(held updateOp) {
	u.opMu.Lock()
	if u.op == held {
		u.op = opIdle
	}
	u.opMu.Unlock()
}

// markRestartPending 在安装/回滚成功后落「重启待定」，直到进程重启才失效（不复位）：
// 重启失败（交接子进程拉不起来、进程继续存活）也只记日志，不放开写 exe 的路径。
func (u *Updater) markRestartPending() {
	u.opMu.Lock()
	u.op = opRestartPending
	u.restartFailed = false
	u.opMu.Unlock()
}

// readVersion 按策略探测产物版本；CLI 零值策略下逐字复用 readBinaryVersion。
func (u *Updater) readVersion(exe string) string {
	if u.strategy.ReadVersion != nil {
		return u.strategy.ReadVersion(exe)
	}
	return readBinaryVersion(exe)
}

// ScheduleRestart 起 goroutine 睡 500ms 后交接重启，调用方先写完 200 响应再调。
// 重启前先 prepareRestart 收尾进行中 Thread（标 interrupted＋落盘），
// 新进程启动恢复时 ResumeInterrupted 续跑；收尾失败只记日志仍重启
// （停在已取消状态更糟；收尾失败仅 Sync 首错，逐 Thread 标记已单独落盘）。
func (u *Updater) ScheduleRestart() {
	go func() {
		time.Sleep(updateRestartDelay)
		if u.prepareRestart != nil {
			if err := u.prepareRestart(); err != nil {
				slog.Error("重启收尾落盘失败，仍继续重启", "err", err)
			}
		}
		exe, err := locateExecutable()
		if err != nil {
			slog.Error("重启定位二进制失败", "err", err)
			u.abortPrepare()
			return
		}
		if u.strategy.Restart != nil {
			if u.strategy.Restart(exe) {
				return // 桌面 quit 回调是异步的：重启方案已交出去，绝不能在这再跑一次 abortPrepare
			}
		} else if u.doRestart(exe) {
			return // 新实例已拉起，旧进程正在退出，绝不回滚重启收尾
		}
		// 能返回到这里只有拉起新实例失败（已记日志）：进程继续存活，回滚重启收尾。
		u.abortPrepare()
	}()
}

// setCache 以本次拉取的 release 刷新缓存，LatestVersion 统一取 rel.TagName。
func (u *Updater) setCache(rel ReleaseInfo, hasUpdate, canRollback bool) {
	info := apicontract.UpdateInfo{
		CurrentVersion: u.current,
		LatestVersion:  strings.TrimSpace(rel.TagName),
		HasUpdate:      hasUpdate,
		CanRollback:    canRollback,
		ReleaseName:    rel.Name,
		ReleaseBody:    rel.Body,
		ReleaseURL:     rel.HTMLURL,
		PublishedAt:    rel.PublishedAt,
	}
	u.mu.Lock()
	u.cached, u.cachedAt = info, time.Now()
	u.mu.Unlock()
}

// fetchRelease 拉 releases/latest 全量（PerformUpdate 决策与换包共用），与 fetchLatest 共用 fetchReleaseMeta。
func (u *Updater) fetchRelease(ctx context.Context) (ReleaseInfo, error) {
	return u.fetchReleaseMeta(ctx)
}

// fetchChecksums 拉 release 内 checksums.txt，返回三态（不再用 nil,nil 混表两种意思）：
//   - present=false, err=nil：release 确实没有 checksums.txt 资产，调用方可跳过校验；
//   - present=true,  err=nil：已解析出至少一条合法校验和，调用方必须校验；
//   - err!=nil：资产存在但下载/解析失败，必须中止更新（不得退化成“无校验文件”跳过）。
func (u *Updater) fetchChecksums(ctx context.Context, rel ReleaseInfo) (map[string]string, bool, error) {
	for _, a := range rel.Assets {
		if strings.ToLower(strings.TrimSpace(a.Name)) != updateChecksumName {
			continue
		}
		data, err := u.downloadBytes(ctx, a.BrowserDownloadURL)
		if err != nil {
			return nil, false, fmt.Errorf("下载 %s 失败，拒绝安装未校验的更新: %w", updateChecksumName, err)
		}
		sums := parseChecksums(data)
		if len(sums) == 0 {
			return nil, false, fmt.Errorf("%s 解析失败：无合法校验和行，拒绝安装未校验的更新", updateChecksumName)
		}
		return sums, true, nil
	}
	return nil, false, nil
}

// matchAssetFor 按策略挑资产；nil 策略走 CLI 裸二进制匹配。
func (u *Updater) matchAssetFor(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, error) {
	if u.strategy.MatchAsset != nil {
		return u.strategy.MatchAsset(assets, goos, goarch)
	}
	return matchAsset(assets, goos, goarch)
}

// canRollback 按策略判断是否留有可回滚的备份。
func (u *Updater) canRollback() bool {
	if u.strategy.BackupExists != nil {
		return u.strategy.BackupExists()
	}
	return exeBackupExists()
}
