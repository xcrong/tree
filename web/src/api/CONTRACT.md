// API client：严格按新后端契约（R3，无任何历史兼容）。
//
//   GET    /api/health
//   GET    /api/branches -> [{id,title,archived,threadIds,activeThreadCount,workspaces}]（空库可为空，后端不再自动建 Branch；
//     列表全量含已归档 Branch，archived 字段标出——活跃树由前端按 archived 过滤，归档管理列已归档并取消归档）
//   POST   /api/branches {title?,path?} -> 201 Branch（只建 Branch+落盘，不跑 loop；
//     path 为空=临时 Branch；非空须绝对路径已存在目录否则 400；空标题取 path Base 或“临时 Branch”）
//   GET    /api/branches/{branchId} -> Branch
//   DELETE /api/branches/{branchId} -> 级联删 Branch 下整棵子树（跑中整单 409，不存在 404；照旧硬删，不因归档而变）
//   POST   /api/branches/{branchId}/archive {archived} -> 200 {}（Branch 归档/取消归档：归档级联归档该 Branch 下整棵
//     Thread/SubThread 子树（记归档前状态+归属、清未读/队列、允许运行中=中断语义，不是 409）；取消归档只恢复 Branch 自身，
//     threads 保持归档；不存在 404；SSE 级联 thread.archived 先行、末条 branch.archived {payload:true|false}）
//   POST   /api/branches/{branchId}/threads {title?,providerId?,model?,thinkingEffort?} -> 201 Thread 全量
//     （无 workspaces 入参，工作区后端从 Branch 快照派生，空 Branch兜底 /tmp/tree；已归档 Branch 409；
//     providerId/model 都空时由后端按 [defaults.master] 补绑定，master 空回落全局当前 [defaults].provider/model；
//     底栏切换只影响当时所在 Thread，不写新 Thread 默认）
//   GET    /api/super -> Super Tree 单例总管 Thread 摘要（与 Branch threads 列表项同形：
//     kind="super"、title="Super Tree"、branchId=""、workspaces=[]；启动无条件拉取并入 threads 并集，
//     失败降级无置顶入口；其余端点 prompt/steer/ask/provider/draft/SSE 全复用普通 Thread）
//   GET    /api/threads/{id} -> Thread/SubThread（共用 th_ 序列，先主后子；不存在 404，存在但大字段/消息流懒载入失败 503 且不返回零值快照）
//     消息分页：?tailRounds=N（1-100）只下发最近 N 轮，?before=<下标>&rounds=N 下发该下标之前最近 N 轮（向上滚动懒加载）；
//     回包 messagesFrom=messages[0] 全量下标、hasMoreBefore=窗口前还有更早轮次，messageCount 恒全量条数；无参=全量。
//     前端默认 tailRounds=15，批注锚在未加载分页时逐页 before 懒加载后定位。
//   POST   /api/threads/{id}/fork {messageIndex} -> 201 Thread 全量（从该条 user 消息分叉出新主 Thread：
//     历史只到该条之前，该条内容进新 Thread 的 draft 草稿待编辑，不自动发送）
//   POST   /api/threads/{id}/prompt {blocks:[{kind,text?/imageId?}]} -> {taskId}（唯一图文入口，按序落盘）
//   POST   /api/threads/{id}/steer {blocks}（跑中转向，与 prompt 同口径）
//   POST   /api/threads/{id}/queue {blocks}（排队：跑中把提示词排进持久化 WakeQueue，200 空 taskId，
//     本轮终态后自动起新 turn 消费；空闲直接按 prompt 起新 turn，200 新 taskId；跑中仅纯文本块，
//     跑中/空闲由后端按真实运行态分流）
//   POST   /api/threads/{id}/prompt /steer /queue /fork /compact 均带 Idempotency-Key（按 method+path+key 缓存，只回放 2xx 响应十分钟，不重做）；
//     archive 不带：它是目标态切换（archived true/false），同 key 回放上次「无操作成功」会吞掉反向切换
//   GET    /api/threads/{id}/commands -> [{name,description}]（斜杠命令，只读）
//   GET    /api/threads/{id}/files?q=&limit= -> [{path}]（工作区文件相对路径，@ 补全，只读）
//   GET    /api/threads/{id}/fs?path=&hidden=&limit= -> {path,parent,entries:[{name,path,isDir,size?,hidden?}],truncated}
//     （页面内只读目录浏览；path 相对工作区根、空=根，或用户家目录/临时目录下的绝对路径；拒绝 .. 与逃出边界的软链；
//       hidden=1 才含点开头项；目录在前文件在后、按名大小写不敏感排序；limit 默认 500 上限 2000，超出 truncated=true；
//       path/parent/entries[].path 相对根时相对根、"/" 分隔，根 parent=""；绝对路径目录时回绝对路径；
//       Thread 不存在/无工作区/目录不存在回中文 404）
//   GET    /api/threads/{id}/path?path= -> {path,kind}（kind ∈ file|dir|missing|denied；
//     工作区相对路径或允许的绝对路径（用户家目录与临时目录，系统路径不开放）判定，
//     缺失回 missing、不在允许根内回 denied（均不算错）；其余越界/非法路径仍回中文错。
//     供前端点路径 chip 时决定在「文件」分栏预览文件、定位目录还是提示/退化）
//   POST   /api/threads/{id}/paths {paths:[...]} -> {items:[{path,kind}]}（批量判存在性，去重保序；
//     单批 ≤200 条，超出回 400；单条非法/越界省略该项不影响其余（denied 照回，前端据此退化）；
//     前端渲染消息时汇聚路径 chip 探一次，确认 missing/denied 的 chip 退化成普通 code 不再高亮可点）
//   GET    /api/threads/{id}/file?path= -> {path,kind,size,text?}（只读单文件，同一路径安全边界；
//     kind ∈ text|image|binary|too_large：>1 MiB 回 too_large 不读内容，图片扩展名回 image 不带文本，
//     非 UTF-8 或含 NUL 回 binary，其余回 text 带全文；目录/不存在/越界回中文错，404 语义用 ErrNotFound）
//   GET    /api/threads/{id}/file-raw?path= -> 原字节（Content-Type 按扩展名、Content-Disposition: inline，
//     附带 nosniff + sandbox CSP；同一路径安全边界，供图片 viewer 与下载；目录/不存在/越界回中文错）
//   POST   /api/threads/{id}/compact {mode?} -> {mode,before,after}（手动压缩：空/snapshot/local 均归一成
//     local 无 LLM 本地归档，只有显式 soft 走 LLM 摘要；before/after 为压缩前后消息条数，非法 mode 400，跑中 409，不存在 404）
//   POST   /api/threads/{id}/interrupt
//   POST   /api/threads/{id}/pause -> 200 {}（协作式暂停：仅 running 且未归档可暂停，否则 409，不存在 404；
//     只登记 paused 并打断在途 ctx，由 loop 在边界落 paused，不级联子树）
//   POST   /api/threads/{id}/resume -> 200 {}（恢复 paused/suspended：置 running 并起新 turn 从已落盘历史续跑，其它状态 409，不存在 404）
//   DELETE /api/threads/{id}（Thread 级联删整棵子树，先子后父逐条发 thread.deleted）
//   POST   /api/threads/{id}/archive {archived}
//   POST   /api/threads/{id}/seen -> 清该顶层 Thread 的未读终态标记（落盘 meta + 发 thread.seen；已读 no-op 仍 200，不存在 404）
//   POST   /api/threads/{id}/ask/answer {askId,optionIndex} 点选 / {askId,freeText} 自由输入 -> 200 {}
//     （回答 ask_user 待答问题，挂起的 turn 以工具结果续跑；askId 对不上/无待答问题 409，不存在 404；
//      待答问题落盘 meta 并经 thread.ask_changed {pendingAsk|null} 同步，全量 DTO 带 pendingAsk 明细、
//      摘要 DTO 只带 needsUser，刷新/重启后卡片原样恢复可答）
//   GET    /api/threads/{id}/comments -> [commentDTO]（边注评论列表，数组 + X-Event-Cursor；Thread 不存在 404）
//   POST   /api/threads/{id}/comments {anchor:{seg?,block?,lead,tail?,prefix?,suffix?},excerpt,body} -> 200 commentDTO
//     （创建即 status=open；excerpt/body/lead 必填，摘录上限 4000 字、正文 20000 字，越限/缺失/非法锚 400，Thread 不存在 404）
//   PATCH  /api/threads/{id}/comments/{commentId} {body?,status?} -> 200 commentDTO（指针语义：未传=保持；
//     status 只认 open|resolved；两者都未传或值非法 400，Thread/评论不存在 404）
//   DELETE /api/threads/{id}/comments/{commentId} -> 200 {}（Thread/评论不存在 404）
//     commentDTO={id,threadId,anchor,excerpt,body,status,createdAt,updatedAt}（时间 RFC3339）；
//     评论独立于消息流/meta.json：不进模型上下文、不 bump Thread.Rev，created/updated/deleted 经 SSE thread.comment_* 同步
//   GET    /api/threads/{id}/btw -> {records:[btwRecordDTO]}（侧问历史，首轮创建时间升序；无记录回空数组不 404）
//   POST   /api/threads/{id}/btw {question,recordId?} -> 200 btwRecordDTO（recordId 空=新 topic，非空=该 topic 追加 follow-up；
//     同 Thread 已有侧问在跑 409；question 必填且 ≤20000 字、recordId 非 btw_ 前缀 400；Thread 不存在 404）
//   POST   /api/threads/{id}/btw/cancel {recordId?} -> {cancelled:bool}（取消在跑的侧问，保留已收部分文本；无在跑 false）
//     btwRecordDTO={id,threadId,turns:[{question,answer,status,createdAt,updatedAt,error?}]}（status∈running|complete|cancelled|error|interrupted；
//     遗留 running 读取时改判 interrupted，绝不自动重发）；侧问独立于消息流/meta.json：不进模型上下文、不 bump Thread.Rev、
//     不写审计；增量经 SSE thread.btw_delta {recordId,turnIndex,text,kind?}（瞬时：kind 空=正文进 answer，
//     reasoning=思考增量、tool=工具行走马灯，后两类只展示不入 sidecar），running→终态经 thread.btw_record {record}。
//   GET    /api/inbox -> 需处理顶层 Thread 摘要数组（等你决策 needsUser 置顶、组内最早提问在前，
//     其余未读按 DoneAt 倒序 + X-Event-Cursor；摘要 DTO 增 unread/doneAt/needsUser；
//     Super Tree 派发出去的 Thread 不进本列表——终态与待答经 done 块回传总管，人的收件箱只留自己派的活与 Super 产出的事项）
//   POST   /api/inbox/seen -> 清全部未读顶层 Thread（逐条落盘并发 thread.seen；不清待答问题）
//   GET    /api/dash -> 侧栏 Super Tree dash 聚合 {running[],waiting[],branches[{id,running,waiting}],today{succeeded,failed,usageTokens}}
//     running/waiting 只列顶层 Thread（SubThread 运行折进父 runningKids，startedAt=本轮开始时刻）；
//     Super 单例不进列表（卡片头状态点承担）；today 按 turn 记录归日（完成/失败只数顶层轮，用量含 SubThread）
//   GET    /api/threads/{id}/git/changes -> {isGit,branch,hash,ahead,behind,insertions,deletions,changes[]}（Git 视图状态栏 + 变更列表）
//   GET    /api/threads/{id}/git/file-diff?path=&staged=&oldPath= -> {binary,tooLarge,image?,lines[]}（binary 图片带 image 侧元数据）
//   GET    /api/threads/{id}/git/file-image?path=&staged=&oldPath=&side=old|new -> 单侧图片字节（只读，不存在/非图片 404）
//   GET    /api/threads/{id}/git/commit/{rev}/image?path=&oldPath=&side=old|new -> 提交单侧图片字节（相对第一父提交，只读）
//   POST   /api/threads/{id}/git/{stage,unstage,discard,hunk,conflict,commit} -> {ok}
//   GET    /api/threads/{id}/git/{history,commit/{rev},branches,stashes,remotes,worktrees} + 对应写操作
//   GET    /api/threads/{id}/context -> {used,limit,limitSource,threshold,messages,model?,providerId?}（底栏容量树；
//     messages 为请求消息条数真值恒下发，model/providerId 解析不到时省略；不存在 404）
//   GET    /api/threads/{id}/terminal (WebSocket，Thread 工作区 PTY shell：上行文本 JSON write/resize/claim，下行文本控制帧+二进制输出；必带 ?slot=tab:terminal:N|right:main|2|3 命名空间实例键；cwd 取服务端 Thread 工作区，Super 线程（无工作区）回落 $TMPDIR/tree，其余无工作区 Thread 400；围栏：仅 loopback + 同源，跨站/异 Origin/非本机 403)
//   POST   /api/threads/{id}/git/pull -> {ok,message,git}（快进拉取，失败抛 {error} 原文）
//   POST   /api/threads/{id}/git/push -> {ok,message,git}（推送当前分支，失败抛 {error} 原文）
//   GET    /api/providers -> [{id,current,kind,baseUrl,keySource,model,modelProfiles}]
//   POST   /api/providers {id,kind,baseUrl,modelProfiles?,apiKey?,apiKeyEnv?,apiKeyFile?} -> 201
//   PUT    /api/providers/:id 同体更新（ModelProfiles/kind 指针语义：未传=保持，非nil=整体替换/覆盖，kind 显式空=清除默认逐模型指定；baseUrl 空=保持；三 Key 全空=保持原 Key；模型不可写，只经 POST /current 落盘；每模型档案可带 kind 端点格式）
//   DELETE /api/providers/:id
//   GET    /api/providers/{id}/models -> {models,source,error?,details?}（details 仅上游成功时有，含 reasoning/reasoningLevels/contextTokens/maxOutputTokens）
//   POST   /api/providers/models/preview {kind,baseUrl,apiKey?...} -> 同上（未落盘表单值直拉）
//   POST   /api/providers/current {id, model?}
//   GET    /api/config/defaults -> {provider,model?,master?,kinds?,llmJudgeContinue,autoThinkingEffort,retryEnabled,validEfforts}
//     （[defaults].provider/model 为底栏当前选择，master 对应 [defaults.master] 主线程默认，仅影响新建 Thread；
//        retryEnabled 缺省 true；PUT 省略 retryEnabled 保持原值）
//   PUT    /api/config/defaults（master/kinds 同形：provider/model/thinkingEffort；master 未设则省略字段）
//   GET    /api/config/tools -> {tools:[{name,description?,readOnly?,disabled}],disabled:[...]}
//     （[tools].disabled 归一名单真源，含未注册名如未连接的 MCP；tools 为注册表全量按 name 排序，
//       disabled 字段取自运行时禁用快照；GET 未启用回 501）
//   PUT    /api/config/tools {disabled:[...]} -> 最新 ToolsState（严格拒未知字段，disabled 必填；
//     空数组=全部放行；trim/去空/去重/排序由后端归一，落盘成功后热生效）
//   POST   /api/fs/pick -> {path:string|null,cancelled}（宿主机原生系统框；501 表示不支持，降级为弹窗备选按钮）
//   GET    /api/fs/list?path=&hidden=&limit= -> {path,parent,home,entries:[{name,path,isDir:true}],truncated}
//     （只列子目录；path 空/~ 为家目录，支持 ~/... 与相对路径；软链解析为真实绝对路径；
//       hidden=1 才含点开头项；按名字大小写不敏感排序；limit 默认 200 上限 2000，超出 truncated=true；
//       不存在 404 / 非目录 400 / 无权限 403，错误体 {error} 中文）
//   GET    /api/fs/complete?path=<typed> -> {folder,prefix,path,exists,missing,entries:[{name,path,isDir:true}],truncated}
//     （folder=沿 typed 向上最近的已存在目录；prefix=末段名字前缀；path=可直接使用或新建的目标绝对路径；
//       exists 表示 path 已是目录；missing=从 folder 到 path 尚缺的各级段名；entries≤50 为 folder 下前缀匹配子目录）
//   POST   /api/fs/mkdir {path} -> {path}（MkdirAll 建缺失各级目录，已存在原样；返回解析后绝对路径）
//   GET    /api/fs/search?path=<base>&q=<query> -> {entries:[{name,path,isDir:true}],partial}
//     （base 下只搜目录，名字大小写不敏感、前缀命中优先，跳过隐藏目录与软链；
//       最多访问 20000 条目、2s deadline、回 20 条，触及上限回 partial=true；q 空直接回空）
//   GET    /api/fs/recent -> {folders:[...]}（后端持久化 ~/.local/share/tree/recent-folders.json，0600 原子写；
//     最多 8 条去重新的在前，形状不对当空；POST /api/branches 创建成功且 path 非空时记入解析路径，临时 Branch 不记）
//   GET    /api/events  (SSE，事件形如 {type, threadId, parentThreadId?, branchId?, taskId?, callId?, payload, at}；
//     信封额外带 v/seq/epoch/rev/baseRev，每条带 `id: <epoch>-<seq>` 行，首连可带 ?since=<epoch>-<seq>，
//     游标不可续传时发具名帧 `event: resync`)
//
// 已删除：POST /api/threads/{id}/subthreads（前端不再手建子，唯一开子入口是 agent 的 spawn 工具），
//   PUT /api/threads/{id}/workspaces（前端不再绑定工作区）。
//
// JSON 键：id/branchId/parentThreadId/kind/title/status/children/messages/summary/verdict/workspaces/providerId/model。
// 无 depth/parentId/goal，无 provider 别名（只认 providerId）。
// 后端未就绪（fetch 失败/非 2xx）时调用方显示离线空态，不编假数据。
// 非 2xx 统一抛出后端 {error} 原文（中文），调用方直接展示 err.message。

