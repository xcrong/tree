// 与 internal/domain/tree.go + internal/transport/http.go 对齐的前端类型。
// 字段名严格跟新后端契约：id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model。
// Branch{id,title,threadIds} 只装 Thread ID；Thread/SubThread 全量走 /api/threads/{id}。
// 旧键 depth/parentId/goal 与 provider 别名全部作废，不做任何历史兼容。

export type Status =
  | "pending"
  | "running"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "interrupted"
  | "paused"
  | "suspended"
  | "archived";

// worker/explorer/reviewer 是 SubThread 工种；super 是单例特殊顶层 Thread（Super Tree 总管，
// branchId=""、workspaces=[]、不归属任何 Branch，GET /api/super 取其摘要，其余端点复用普通 Thread）。
export type ThreadKind = "worker" | "explorer" | "reviewer" | "super";

// 后端 Block.Kind：text | reasoning | reasoning_summary | toolcall | toolresult | dispatch | done | image
//（dispatch=父 Thread 派发给 SubThread的首条指令，按 user 文本透传；done=子终态回父的一行完成提示，Name=SubThread ID供跳转，Text=完整结果供 provider 消费，展示层默认只显首行、展开卡显回报正文）。
//（image=图片附件引用，Name=attID，Args=mime，Text=alt，jsonl 只存引用不存 base64）。
// compact=压缩落盘块（Role 恒为 user，单块独占一条消息，流里可有多个）：压缩发生时追加在流尾，
// 之后的新消息接在它后面——块留在它发生的位置（展示流是线性时间流，不插进历史）。
// summary 系（旧 auto/soft）的 Text 为压缩摘要正文；snapshot 系 Text 为空、原文只在快照文件里；
// local 系（默认）的 Text 为本地归档说明，规范文本源与本地渲染帧在 archivePath 指向的版本化归档里；
// 元数据走 compact 对象（mode/before/after/at/snapshotPath/archivePath/version/frames/omittedChars），历史渲染走压缩卡片，不再伪装成用户引用。
// compact_progress=压缩中的特殊进度块（只走 SSE，不落盘/不进正式历史），Text 为压缩摘要增量；
// 压缩结束时后端发 compact_progress_done，前端据此清除该块。
// reasoning=原文思考；reasoning_summary=摘要展示块（Text 为摘要文本）。
// 加密思考块后端已在 transport 过滤，前端没有这个块，不加入类型（见 BlockStream 兜底跳过）。
export type BlockKind =
  | "text"
  | "reasoning"
  | "reasoning_summary"
  | "toolcall"
  | "toolresult"
  | "dispatch"
  | "done"
  | "image"
  | "compact"
  | "compact_progress";

// 压缩块元数据（Kind==compact 时有效，后端 blockDTO.compact 下发）。
export interface CompactMeta {
  mode: "local" | "auto" | "soft" | "snapshot";
  before?: number;
  after?: number;
  at?: string;
  snapshotPath?: string;
  archivePath?: string;
  version?: number;
  frames?: number;
  omittedChars?: number;
}

// 引用块高亮定位锚（纯展示元数据，不进模型上下文）：seg=源段 segKey（DOM #seg-<key>）、
// block=源块 key（容器 data-block）、lead/tail=选区首尾原文片段（已去空白）、
// prefix/suffix=选区前后上下文（已去空白，同块多次命中时消歧）。
// 定位在渲染期按去空白归一化后的文本搜索现场算 Range，不用 DOM 偏移（渲染器换版偏移会漂）。
export interface QuoteAnchor {
  seg?: string;
  block?: string;
  lead?: string;
  tail?: string;
  prefix?: string;
  suffix?: string;
}

// 引用块元数据（Kind==text 的用户「引用前文 + 评论」块）：引文摘录 + 评论 + 定位锚。
// 后端随 block.quote 下发，历史侧据此渲染引用卡片并高亮被引用的前文。
// commentId 为关联的边注评论 ID（空=旧引用块无关联）。
export interface QuoteInfo {
  text: string;
  comment: string;
  anchor?: QuoteAnchor;
  commentId?: string;
}

export type CommentStatus = "open" | "resolved";

// 历史正文选区上的边注评论：独立于消息流/meta.json，由后端 comments.json 持久化、经 SSE 同步。
export interface CommentInfo {
  id: string;
  threadId: string;
  anchor: QuoteAnchor;
  excerpt: string;
  body: string;
  status: CommentStatus;
  createdAt: string;
  updatedAt: string;
}

// /btw 侧问：生命周期状态与后端 domain.BtwStatus 一致。
// interrupted = 进程在跑中退出后读取时改判（绝不自动重发）。
export type BtwStatus = "running" | "complete" | "cancelled" | "error" | "interrupted";

// 一轮旁路问答：question 为提问原文，answer 为回答（流式累积），createdAt/updatedAt 为 RFC3339。
export interface BtwTurn {
  question: string;
  answer: string;
  status: BtwStatus;
  createdAt: string;
  updatedAt: string;
  error?: string;
}

// 一个 /btw topic：turns[0] 为首轮，其后为 follow-up。
// 后端落 sidecar（<th_ID>/btw/<recordId>.json），不进主消息流、不 bump Rev。
export interface BtwRecord {
  id: string;
  threadId: string;
  turns: BtwTurn[];
}

export interface Block {
  Kind: BlockKind;
  Text: string;
  ToolID: string;
  Name: string;
  Args: string;
  IsErr: boolean;
  // 压缩块元数据（compact 块）：mode 恒有值，其余缺失按未知处理。
  Compact?: CompactMeta;
  // 引用块元数据（text 块）：后端 block.quote 归一，缺引文/评论按普通文本块处理。
  Quote?: QuoteInfo;
}

export type Role = "user" | "assistant" | "tool";

export interface Message {
  Role: Role;
  Blocks: Block[];
  // 落盘时间章 RFC3339 UTC（后端 engine 盖章；缺失/非法不显示）。
  At?: string;
}

export interface Workspace {
  Path: string;
  Repo: string;
  Scope: string[];
  ReadOnly: boolean;
}

// Branch：只装 Thread ID，不跑 loop。Thread列表走 Branch.threadIds + GET /api/threads/{id}。
// threadIds 恒为全量顶层 Thread ID（含归档，供级联删除等口径）；
// activeThreadCount 由后端按真实状态统计未归档顶层 Thread 数，侧栏 Branch 行只读它，
// 不依赖该 Branch 是否已展开/摘要是否已加载。
// archived 是归档态：归档 Branch 从侧栏活跃树隐藏（并级联归档其下 Thread），
// 归档管理里列出并可取消归档（只恢复 Branch 自身，threads 保持归档）。
// workspaces 快照只 0 或 1 个：有则为绑定目录，无则为空（临时 Branch）；展示层据此显示路径或“临时 Branch”。
// 侧栏 Super Tree dash 聚合（GET /api/dash，后端全量真相，不依赖前端展开了哪些 Branch）。
// running/waiting 只列顶层 Thread（SubThread 运行折进父 Thread 的 runningKids）；
// branches 是各 Branch 的状态计数（折叠行也看得见）；today 是今日完成/失败/用量。
export interface DashThread {
  id: string;
  branchId: string;
  title: string;
  // 本轮开始时刻 RFC3339（运行时长）；缺失=未知，不编造。
  startedAt?: string;
  runningKids?: number;
}
export interface DashBranchCount {
  id: string;
  running: number;
  waiting: number;
}
export interface DashData {
  running: DashThread[];
  waiting: DashThread[];
  branches: DashBranchCount[];
  today: { succeeded: number; failed: number; usageTokens: number };
}

export interface Branch {
  id: string;
  title: string;
  archived: boolean;
  threadIds: string[];
  activeThreadCount: number;
  workspaces: Workspace[];
}

// Thread累计用量（前端归一后的展示形态，唯一来源是 utils/usage.normalizeUsage；
// 缺失按 undefined=未知处理，不编 0）。
export interface ThreadUsage {
  inputTokens?: number;
  outputTokens?: number;
  cachedTokens?: number;
  /** 上轮 provider 流的输出生成速度（输出 ÷ 流时长）；0/缺失=未知。 */
  lastTps?: number;
}

// 底栏后端状态（显式枚举，由调用方给；灯色/空闲态只看它，绝不从展示文案反推——
// 文案走 i18n 后必然被翻译改写，靠文案正则反推的状态灯会随文案漂移）：
// - idle       connected 且无跑中任务（后端空闲；底栏只留圆点不显示文案）
// - notice     有文案的 ok 态（压缩完成等提示）：灯绿但文案必须可见——归 idle 会被 !isIdle 吞掉文案
// - connecting 启动探活/重试连接中（文案「连接中…」；此时 live 还没拉通，灯仍灰）
// - busy       有跑中任务：running / 工具执行中 / compact 中 / 续跑提示
// - retry      可恢复错误退避重试中
// - paused     停态：paused / suspended（可续跑，灯灰）
// - failed     失败/错误：失败文案、已中断、已取消（灯红）
// - offline    后端不可达（live 未拉通时灯灰，已拉通时红）
export type BackendState =
  | "idle"
  | "notice"
  | "connecting"
  | "busy"
  | "retry"
  | "paused"
  | "failed"
  | "offline";

// 底栏瞬时状态写入口：state 显式给（灯色/空闲态唯一依据），text 只做展示。
export type SetBackend = (state: BackendState, text: string) => void;

// 底栏状态：provider/model/thinkingEffort 由 App 从选中 Thread/供应商直派生；
// backendState+backend 是瞬时后端状态与其展示文案（状态与文案拆开，见 BackendState 注释）。
export interface StatusInfo {
  provider: string;
  model: string;
  thinkingEffort: string;
  /** 灯色/空闲态唯一判定源。 */
  backendState: BackendState;
  /** 只展示（走 i18n），不参与任何判定。 */
  backend: string;
}

// 底栏 git 一眼状态（GET /api/threads/{id}/git 回包，workdir 只从服务端 Thread 取）。
// isGit=false=非 git 仓（/tmp/tree、空目录等），前端直接隐藏该段，不抛错。
export interface GitStatusInfo {
  isGit: boolean;
  branch?: string;
  hash?: string;
  // upstream 如 origin/main，空=无 upstream，底栏据此决定是否显示推拉按钮。
  upstream?: string;
  ahead?: number;
  behind?: number;
  staged?: number;
  unstaged?: number;
  untracked?: number;
  insertions?: number;
  deletions?: number;
  dirty?: boolean;
}

// 底栏上下文容量（GET /api/threads/{id}/context）：
// used 为上轮服务端 InputTokens 真值（首轮前/压缩后为 0，展示层按尚无真值处理，不冒充已用 0）；
// limit/threshold 为 token 数口径值，messages 为上轮请求的消息条数（len 真值）；
// limitSource=profile（模型档案真值）|default（默认 300k 兜底，limit>0 但非档案真值）|unknown（上限未知，limit=0）。
// 全字段可选：后端字段缺失/脏值在 fetch 边界归一为省略，展示层按“未知”处理。
export interface ContextInfo {
  used?: number;
  limit?: number;
  limitSource?: "profile" | "default" | "unknown";
  threshold?: number;
  messages?: number;
  model?: string;
  providerId?: string;
}

// ---- Git 视图（GET /api/threads/{id}/git/*，crossh 风格 6 页）----
// 变更状态：M 修改 / A 新增 / D 删除 / R 重命名 / ! 冲突 / ? 未跟踪。
// staged=true 是索引侧、false 是工作区侧（同一路径两侧可各占一行）。
export type GitChangeStatus = "M" | "A" | "D" | "R" | "!" | "?";

export interface GitChange {
  path: string;
  oldPath?: string;
  status: GitChangeStatus;
  staged: boolean;
  insertions: number;
  deletions: number;
}

// GET /api/threads/{id}/git/changes：状态栏（分支/短 hash/计数/增删行）+ 变更列表同一份数据。
// truncated=true 表示变更列表超限被截断，前端需要提示。
export interface GitChangesResult {
  isGit: boolean;
  branch?: string;
  hash?: string;
  ahead?: number;
  behind?: number;
  insertions?: number;
  deletions?: number;
  changes: GitChange[];
  truncated?: boolean;
}

// 差异行：hunk 行的 text 是 `@@ -a,b +c,d @@` 原文，hunkIndex 从 0 起；
// 未跟踪文件的 add 行没有 hunkIndex/oldLn。
type GitDiffLineKind = "hunk" | "ctx" | "add" | "del";

export interface GitDiffLine {
  kind: GitDiffLineKind;
  hunkIndex?: number;
  oldLn?: number;
  newLn?: number;
  text: string;
}

export interface GitImageSide {
  mime: string;
  size: number;
  version?: string;
}

export interface GitFileDiff {
  binary?: boolean;
  tooLarge?: boolean;
  image?: { old?: GitImageSide; new?: GitImageSide };
  lines: GitDiffLine[];
}

// 历史/提交：entries 与 commit summary 同形（parents 多于一个即合并提交）。
export interface GitCommitSummary {
  id: string;
  shortId: string;
  author: string;
  date: string;
  subject: string;
  parents: string[];
}

type GitHistoryEntry = GitCommitSummary;

type GitRefKind = "branch" | "remote" | "tag" | "head";

export interface GitRef {
  name: string;
  target: string;
  kind: GitRefKind;
  current: boolean;
}

export interface GitHistory {
  entries: GitHistoryEntry[];
  refs: GitRef[];
}

export interface GitCommitFile {
  path: string;
  oldPath?: string;
  insertions: number;
  deletions: number;
  binary: boolean;
}

export interface GitCommitDetail {
  summary: GitCommitSummary;
  body: string;
  files: GitCommitFile[];
}

export interface GitBranch {
  name: string;
  current: boolean;
  upstream?: string;
  ahead: number;
  behind: number;
  upstreamGone: boolean;
  subject: string;
}

export interface GitStash {
  selector: string;
  id: string;
  date: string;
  message: string;
}

export interface GitRemote {
  name: string;
  fetchUrl?: string;
  pushUrl?: string;
}

export interface GitWorktree {
  path: string;
  head: string;
  branch?: string;
  detached: boolean;
  bare: boolean;
  locked: boolean;
  lockReason?: string;
  prunable: boolean;
  prunableReason?: string;
  isMain: boolean;
}

// Thread 全量（GET /api/threads/{id}，Thread 与 SubThread 共用 th_ 序列）。
// parentThreadId 为空=顶层 Thread；非空=SubThread（R4b 前端用同一 threads 列表装两者，
// 用 parentThreadId 是否存在区分；SubThread 类型即“parentThreadId 必填”的 Thread）。
export interface Thread {
  id: string;
  branchId: string;
  parentThreadId?: string;
  kind: ThreadKind;
  title: string;
  status: Status;
  children: string[];
  // undefined=摘要态（未拉全量）；[] 是已拉全量且空 Thread，两者可区分，避免把未加载误判为空历史。
  messages?: Message[];
  // 分页窗口偏移：messages[0] 在全量消息流中的下标（缺失/0=从头已全量加载到首）。
  // >0 表示更早轮次未加载，向上滚动懒加载补齐；fork/recap 等全局下标须加此偏移。
  messagesFrom?: number;
  // 后端摘要恒带的全量消息条数（纯信息字段，工具结果增量落下后同步更新）；缺失=未知。
  messageCount?: number;
  // per-thread 状态版本（随 meta.json 持久化，后端重启不归零）：事件续传的版本守卫基准。
  // 语义约束：rev 是「这份 messages 对应的版本」——驻留 Thread 只同步摘要字段时会保留本地旧 rev，
  // 不冒充新版本。DTO 恒带 rev（缺失/脏值在 client 边界归一为 0）。
  rev: number;
  summary: string;
  verdict?: string;
  workspaces: Workspace[];
  // 后端 Thread DTO 新增（摘要+全量都有，camelCase）：
  // 有值才展示，无值（空串/缺失）按未绑定处理。
  providerId?: string;
  model?: string;
  // 思考强度（DTO 恒输出，""=历史未设，展示/请求按模型档案默认首档显式解析）；缺失/非字符串在 client 边界归为 ""。
  thinkingEffort: string;
  // 累计用量元数据（摘要+全量都有）：状态栏 ↑ ↓ Hit 即读此，非瞬时 status。
  usage?: ThreadUsage | null;
  // 未发送输入草稿（全量才有，TipTap Doc JSON；null/缺失=无；刷新/重启后靠它恢复输入）。
  draft?: Record<string, unknown> | null;
  // 在途状态：省略=未知/0（不编 0）；明细数组仅全量快照有，摘要态/旧快照可能缺失。
  wakeQueueCount?: number;
  runningBgJobs?: number;
  pendingSteerCount?: number;
  wakeQueue?: WakeQueueItem[];
  bgJobs?: BgJob[];
  // 未读终态结果与最近终态完成时刻（后端 meta.json 唯一真相，经 SSE/DTO 同步；前端不得存 localStorage）：
  // unread 仅 true 时出现（省略/假=已读）；doneAt 为 RFC3339，收件箱倒序与时间展示用。
  unread?: boolean;
  doneAt?: string;
  // 跑中转向待注入队列（每项=一条已盖章 At 的 user 消息，仅全量快照有）；
  // 在消息流尾部稳定空隙逐条 drain 成正式消息，drain 前排在 LiveMarkdown 之后展示为「排队中」。
  pendingSteer?: Message[];
  // 轮末小结（仅非空时存在）：键=该轮最后一条 assistant 消息下标十进制串，值=1–2 句小结；
  // 后端 meta.json 为唯一真相，仅展示用、不进模型上下文。
  recaps?: Record<string, string>;
  // ask_user 待答问题（后端 meta.json 唯一真相，经 SSE/DTO 同步；前端不得存 localStorage）：
  // needsUser 仅 true 时出现（摘要+全量都有，侧栏「等你」徽标/收件箱分级读它）；
  // pendingAsk 明细只在全量快照下发（刷新后靠它原样恢复可答卡片），无待答问题时省略。
  // 与 paused 区分：paused=用户自己停的、等恢复；needsUser=模型挂起等用户决策，优先级更高。
  needsUser?: boolean;
  pendingAsk?: PendingAsk;
}

// ask_user 待答问题（后端 PendingAskPayload 同构；快照 DTO 与 thread.ask_changed 事件共用）。
export interface PendingAsk {
  id: string;
  // 对应 ask_user toolcall 的 ToolID：卡片靠它与消息流里的调用点对位（线性时间流原位渲染）。
  toolCallId: string;
  question: string;
  options: AskOption[];
  allowFreeText?: boolean;
  createdAt?: string;
}

export interface AskOption {
  label: string;
  description?: string;
}

// 在途状态（后端 threadSummaryDTO / threadDTO 新增字段，省略=未知/0，前端不编 0）：
// wakeQueueCount/runningBgJobs/pendingSteerCount 来自摘要与全量 DTO（为 0 时后端省略）；
// wakeQueue/bgJobs/pendingSteer 只在 GET /api/threads/{id} 全量快照下发（空时省略）。
// WakeQueue：SubThread 终态回调 FIFO，父 turn 跑完后逐条起新 turn 消费。
export interface WakeQueueItem {
  name: string;
  source?: "subthread" | "exec" | "user" | "calendar" | "thread_failed" | "thread_succeeded" | "thread_needs_user";
  /** 唤醒块首行，可能缺失/很长，展示层按缺失处理并自行截断。 */
  label?: string;
}

// BgJob：后台 exec 登记；除 id/cmd/status 外都可缺失，running 全在、终态最多 8 条。
export interface BgJob {
  id: string;
  cmd: string;
  status: "running" | "completed" | "failed" | "timeout" | "killed" | "lost";
  startedAt?: string;
  timeoutSec?: number;
  hasExit?: boolean;
  exitCode?: number;
  errText?: string;
  toolCallId?: string;
}

// SubThread：parentThreadId 必填；children 后端保证恒空（SubThread禁开子）。
export interface SubThread extends Thread {
  parentThreadId: string;
}

// SSE 事件：GET /api/events -> {v, seq, epoch, rev?, baseRev?, type, threadId?, parentThreadId?, branchId?, taskId?, callId?, payload, at}。
// 事件统一 thread.* 一套（Thread/SubThread 共用；SubThread 事件带 parentThreadId），另有 branch.deleted
// （ThreadID 为空、branchId 为被删 Branch，各被删 Thread 的 thread.deleted 先行）；branchId-as-Thread 已作废。
// 实际枚举（internal/events/events.go EventType）：
//   thread.created / thread.turn_started / thread.assistant_appended / thread.tool_started / thread.tool_finished /
//   thread.retrying / thread.task_updated / thread.completed / thread.failed / thread.interrupted /
//   thread.title_updated / thread.recap_updated / thread.deleted / thread.archived / thread.seen / thread.compacted /
//   thread.inflight_changed / thread.ask_changed / thread.comment_created / thread.comment_updated / thread.comment_deleted /
//   thread.btw_delta / thread.btw_record / branch.deleted。
// 载荷口径：thread.comment_created/updated payload 为 CommentInfo（小驼峰），thread.comment_deleted 为 string(comment id)；
// thread.btw_delta payload 为 {recordId,turnIndex,text,kind?}（瞬时增量，不落盘；kind 空=正文，
// reasoning=思考增量、tool=工具行走马灯，后两类只展示不入 sidecar），
// thread.btw_record payload 为 {record}（running→终态时的完整 topic 记录）；两者均不带 Rev/BaseRev、不进消息流。
// thread.interrupted payload 为停态字符串 "cancelled"|"interrupted"|"paused"|"suspended"（缺失/非法回退 cancelled）；
// thread.archived payload 为 bool（true=归档，false=取消归档）；thread.assistant_appended 与 thread.tool_finished 均为 {messages,total}；
// thread.retrying payload 为 {attempt,maxAttempts,delayMs,error?}（可恢复错误重试中，瞬时事件不落盘）；
// thread.compacted payload 为压缩后模型窗口条数；thread.task_updated 见下方增量清单。
// thread.recap_updated 是持久事件（带 Rev/BaseRev），payload 为 {index,text}：前端在 rev 守卫对得上时
// 直接把 {index: text} 并进本地 recaps（键=下标十进制串），仅版本/载荷不合法时才回退全量快照；
// thread.inflight_changed payload 为 {wakeQueueCount,runningBgJobs,pendingSteerCount}，直接写本地计数，
// 仅驻留态且计数与明细矛盾时才补拉全量；thread.seen 无 payload，本地在列时只清 unread + 推进 rev。
// thread.ask_changed payload 为 {pendingAsk: PendingAsk|null}（持久事件带 Rev/BaseRev）：非空=新问题挂起、
// 空=已回答/作废/中断，rev 对得上时直接写本地 pendingAsk/needsUser，答案正文随后走 tool_finished 落盘。
//
// 信封（后端 EventBus 统一分配；v/seq/epoch 恒有值，rev/baseRev 只有持久事件才带）：
//   v          schema 版本（当前 1）；
//   seq        全局单调事件序号，只当续传游标用（去重靠 seq <= lastSeq），不参与业务排序；
//   epoch      后端进程启动 ID，变了=重启过，本地游标作废；
//   rev        本次变更后该 Thread 的 rev（持久事件才有）；
//   baseRev    变更前的 rev（持久事件才有）。
// SSE 每条另带 `id: <epoch>-<seq>`，浏览器自动重连自动回带 Last-Event-ID；首连用 ?since=<epoch>-<seq>。
// 游标不可续传时后端发具名帧 `event: resync`（data: {cursor, reason:epoch|evicted|unknown}）：
// 调用方收到后重拉当前可见快照即可自愈。
// task.updated 的 payload 是 provider 增量：
//   {Type:"text_delta",Text} / {Type:"reasoning_delta",Text} /
//   {Type:"reasoning_done",Text} / {Type:"reasoning_summary_delta",Text} / {Type:"reasoning_summary_done",Text}
//   （done=思考块结束的全量文本，前端立即落折叠块，不等 assistant 落盘）/
//   {Type:"tool_args_delta",ToolID,ToolName,ToolArgsDelta} /
//   {Type:"usage",Usage:{InputTokens,OutputTokens,CachedTokens}} / {Type:"done"} / string(重试提示)
//   {Type:"compact_progress",Text} / {Type:"compact_progress_done"}（压缩暂停期进度，据此渲染压缩块）
// task_updated 的 payload 是 provider 增量 Go struct（无 json tag，键名首字母大写，见上方字段清单）；
// usageDTO 显式小驼峰，键名大小写以各自 DTO 为准，不做跨形态兼容。
export interface StreamEvent {
  v: number;
  seq: number;
  epoch: string;
  rev?: number;
  baseRev?: number;
  type: string;
  // branch.deleted 无 threadId（后端 json:"threadId,omitempty"）：消费方先判空再按 Thread 处理。
  threadId?: string;
  parentThreadId?: string;
  branchId?: string;
  taskId?: string;
  callId?: string;
  payload: unknown;
  at: string;
}

// 单模型结构化档案（后端 ModelProfileDTO 传输形态）。
// contextTokens/maxOutputTokens 为 0/缺失=未知（省略，运行时默认 300000/32000）；
// parallelToolCalls/systemPromptUpdates 为 nil/缺失=未知（省略）；
// vision 为 undefined=未声明（运行时默认支持视觉），false=明确不支持，true=明确支持。
export interface ModelProfileDTO {
  id: string;
  // 该模型端点格式；缺失=跟随供应商默认 kind。
  kind?: string;
  contextTokens?: number;
  maxOutputTokens?: number;
  thinkingOptions?: string[];
  parallelToolCalls?: boolean;
  systemPromptUpdates?: boolean;
  vision?: boolean;
}

// provider：GET /api/providers -> [{id,current,kind,baseUrl,keySource,model,modelProfiles}]。
// kind/baseUrl/keySource/model/modelProfiles 为描述字段（keySource 仅来源描述，永无明文；
// model 为该供应商当前/推荐模型，由 [defaults].model 或档案首项派生，不是独立配置项）。
// 旧字段 model/models/thinkingEffort/modelEfforts 已删除，不做任何兼容。
export interface ProviderInfo {
  id: string;
  current: boolean;
  kind?: string;
  baseUrl?: string;
  keySource?: string;
  model?: string;
  modelProfiles?: ModelProfileDTO[];
}

// POST/PUT /api/providers 写入体（transport.ProviderWrite DTO）。
// 更新时三 Key 全空=保持原 Key 不变；ModelProfiles 为指针语义：
// undefined(nil)=保持原样；modelProfiles=[]=清空档案（后端400）。
// kind 同为指针：undefined=保持原默认；显式 ""=清除默认（自动，逐模型端点格式）。
// 模型不在此写：底栏 POST /api/providers/current 落盘 [defaults].model。
export interface ProviderWrite {
  id?: string;
  kind?: string;
  baseUrl: string;
  modelProfiles?: ModelProfileDTO[] | null;
  apiKey?: string;
  apiKeyEnv?: string;
  apiKeyFile?: string;
}

// 默认模型：三字段后端均 omitempty（缺失=未设，由 client 边界归一为省略）。
export interface KindDefault {
  provider?: string;
  model?: string;
  thinkingEffort?: string;
}

// GET/PUT /api/config/defaults。master 是主线程默认（仅影响新建 Thread），kinds 只认 worker|explorer|reviewer。
// llmJudgeContinue 是实验性 LLM 二判续跑开关（缺省 false=关，通用页可开）。
// autoThinkingEffort 是每 turn 自动判定思考强度开关（缺省 false=关，通用页可开）。
// retryEnabled 是可恢复错误自动重试开关（缺省 true=开，通用页可关）。
// validEfforts 是后端 domain.ValidEfforts 下发的有效档位真源（只读展示字段，由 thinking.ts 消费）。
export interface DefaultsInfo {
  provider: string;
  model?: string;
  master?: KindDefault;
  llmJudgeContinue?: boolean;
  autoThinkingEffort?: boolean;
  retryEnabled?: boolean;
  kinds?: Partial<Record<ThreadKind, KindDefault>>;
  validEfforts?: string[];
}

// 模型发现详情：是否支持思考及档位，外加上下文与输出上限（未知时省略）。
// displayName/模态/工具/免费/原生端点为网关扩展展示字段（有则透传，缺失省略），不落盘模型档案。
// vision 为三态：undefined=供应商未说明图像能力（默认支持），true/false=明确声明；前端不自行复算。
export interface ModelDetailDTO {
  model: string;
  displayName?: string;
  reasoning: boolean;
  reasoningLevels?: string[];
  contextTokens?: number;
  maxOutputTokens?: number;
  inputModalities?: string[];
  outputModalities?: string[];
  toolCall?: boolean;
  free?: boolean;
  nativeEndpoints?: string[];
  vision?: boolean;
}

// GET /api/providers/{id}/models -> {models,source,error?,details?}。
// 上游失败也 200，source 为 configured；不存在 404。
// details 仅上游成功时有（含 reasoning/contextTokens/maxOutputTokens）。
export interface ProviderModelsResult {
  models: string[];
  source: "upstream" | "configured";
  error?: string;
  details?: ModelDetailDTO[];
}

// 在线更新：GET /api/version 回包（后端 transport.UpdateInfo，小驼峰）。
// warning 非空=检查失败或预发布提示（此时 hasUpdate 为 false）。
export interface VersionInfo {
  currentVersion: string;
  latestVersion: string;
  hasUpdate: boolean;
  cached: boolean;
  canRollback: boolean;
  releaseName?: string;
  releaseBody?: string;
  releaseURL?: string;
  publishedAt?: string;
  warning?: string;
}

// GET/PUT /api/config/tools：工具开关页（[tools].disabled）。
// disabled 是全量禁用名单（归一排序），含未注册名（如尚未连接的 MCP 工具）。
export interface ToolInfo {
  name: string;
  description?: string;
  readOnly?: boolean;
  disabled: boolean;
}

export interface ToolsState {
  tools: ToolInfo[];
  disabled: string[];
}

// MCP 远程工具（GET /api/mcp/servers -> {servers:[...]}，后端 mcp.ServerStatus 只读展示）。
// tools 为已注册到引擎的远程工具：registeredName=注册名（mcp_<server>_<tool>），
// remoteName=服务端原名，readOnly=true 表示只读（explorer SubThread可见）。
interface MCPToolInfo {
  registeredName: string;
  remoteName: string;
  description?: string;
  readOnly: boolean;
}

export interface MCPServerInfo {
  id: string;
  url: string;
  enabled: boolean;
  connected: boolean;
  error?: string;
  tools: MCPToolInfo[];
}

// POST /api/update 与 POST /api/rollback 回包（后端 transport.UpdateResult）。
// 无更新时 updated=false + alreadyUpToDate=true（200，不抛错）。
// GET /api/update/progress 回包：更新下载/安装实时进度（POST /api/update 在途时轮询）。
export interface UpdateProgress {
  phase: "idle" | "downloading" | "verifying" | "installing" | "done" | "failed" | "uptodate";
  version?: string;
  downloaded: number;
  total: number;
  percent: number;
  error?: string;
}

export interface UpdateResult {
  updated: boolean;
  version?: string;
  alreadyUpToDate?: boolean;
  message?: string;
}

// 斜杠命令（GET /api/threads/{id}/commands）：name 不带前导 /。
export interface CommandInfo {
  name: string;
  description?: string;
}

// 远端目录浏览（folder picker）：所有 path 均为后端解析软链后的真实绝对路径。
// 目录行只列子目录（isDir 恒 true）。
export interface FsDirEntry {
  name: string;
  path: string;
  isDir: true;
}

// GET /api/fs/list?path=&hidden=&limit=
export interface FsListResult {
  path: string;
  parent: string;
  home: string;
  entries: FsDirEntry[];
  truncated: boolean;
}

// GET /api/fs/complete?path=<typed>
// folder=最近的已存在目录，prefix=末段名字前缀，path=可新建/可使用的目标绝对路径，
// exists=path 已是目录，missing=从 folder 到 path 尚缺的各级段名，entries=≤50 条前缀匹配子目录。
export interface FsCompleteResult {
  folder: string;
  prefix: string;
  path: string;
  exists: boolean;
  missing: string[];
  entries: FsDirEntry[];
  truncated: boolean;
}

// POST /api/fs/mkdir
export interface FsMkdirResult {
  path: string;
}

// GET /api/fs/search?path=&q=
export interface FsSearchResult {
  entries: FsDirEntry[];
  partial: boolean;
}

// GET /api/fs/recent
export interface FsRecentResult {
  folders: string[];
}

// 工作区只读文件浏览：所有路径均相对 Thread 工作区根（"/" 分隔）。
export interface WorkspaceEntry {
  name: string;
  path: string;
  isDir: boolean;
  size?: number;
  hidden?: boolean;
}

export interface WorkspaceDir {
  path: string;
  parent: string;
  entries: WorkspaceEntry[];
  truncated: boolean;
}

export type WorkspaceFileKind = "text" | "image" | "binary" | "too_large";

export interface WorkspaceFile {
  path: string;
  kind: WorkspaceFileKind;
  size: number;
  text?: string;
}

// GET /api/threads/{id}/path?path=：工作区相对路径或允许的绝对路径（家目录/临时目录）判定
// （missing=不存在、denied=系统路径等不在允许根内，均不算错）。
export interface WorkspacePathInfo {
  path: string;
  kind: "file" | "dir" | "missing" | "denied";
}

export type WorkspacePathKind = WorkspacePathInfo["kind"];

// POST /api/threads/{id}/paths {paths:[...]}：批量判存在性（非法/越界路径被省略）。
export interface WorkspacePathBatch {
  items: WorkspacePathInfo[];
}
