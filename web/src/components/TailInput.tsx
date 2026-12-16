import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { EditorContent, useEditor } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import { NodeSelection, Selection, TextSelection } from "@tiptap/pm/state";
import { attachmentUrl, listCommands, uploadAttachment, type PromptBlock } from "../api/client";
import type { CommandInfo } from "../types";
import { log } from "../log";
import { hasBlocks, paragraphText, persistThreadDraft, stripDocMarks, tailDrafts, type Doc } from "./tailDrafts";
import {
  SlashInlineGhost,
  TailImage,
  TailImageCtx,
  collectImageFiles,
  nextTailPid,
  sanitizeLoadedDraft,
  slashGhostKey,
  swapDoc,
  type TailEditor,
} from "./tailInputParts";

// 尾部输入块：真多块文档（Notion 式），消息流的最后一个可编辑块。
// 段落与图片节点混排：图片是块节点（inline:false），粘贴/拖拽只拦图片文件
// （文本走默认），在光标处插入图片节点，后台上传成功后按 pid 原位换 remoteUrl。
// 光标原生导航（含块间 Gapcursor，StarterKit 自带）；图片是块可 Backspace/× 删除；
// 上传中（任一 image 节点 uploading=true）禁发，直接 return 等传完；
// 提交按 editor.getJSON().content 原序组 blocks（空段落丢弃，失败未重试的图跳过）。
// 切 Thread 不清输入：内存按 threadId 存草稿（tailDrafts）即时切回；后端按 threadId 落盘兜底
// （1s 节流+切 Thread/卸载/pagehide 刷一次，刷新/重启后靠 initialDraft 装回来；只存文本+已上传图）；
// 本地 objectURL 只在发送成功、节点被删、或该 thread 草稿被丢弃时释放。
// 切走后才回来的上传回调改不到编辑器节点，转为补写该 thread 的草稿 JSON（内存+后端各刷一次）。

// 空命令列表单例：切 Thread 后派生的 cmds 用它，避免每 render 新 [] 击穿 refreshSlash 的 memo。
const EMPTY_CMDS: CommandInfo[] = [];

// /compact 二级：空参等价 snapshot（默认快照硬切），soft 走 LLM 摘要。
const COMPACT_SUBCOMMANDS: CommandInfo[] = [
  { name: "snapshot", description: "默认快照硬切，空参同义" },
  { name: "soft", description: "走 LLM 摘要" },
];

export default function TailInput({
  threadId,
  sending,
  onSend,
  initialDraft,
  autoFocus = false,
  onAutoFocused,
}: {
  threadId: string;
  sending: boolean;
  onSend: (blocks: PromptBlock[]) => Promise<boolean>;
  initialDraft?: Record<string, unknown> | null;
  /** 移动端新建后聚焦：true 时编辑器就绪即 focus 到末尾，聚焦完回调消费。 */
  autoFocus?: boolean;
  onAutoFocused?: () => void;
}) {
  const sendingRef = useRef(sending);
  const onSendRef = useRef(onSend);
  const threadRef = useRef(threadId);
  const initialDraftRef = useRef<Record<string, unknown> | null | undefined>(initialDraft);
  // ref 只在 commit 后同步（render 期写 ref 会被 react/refs 拦）；编辑器回调都在 commit 后触发，
  // 且本同步声明在编辑器装配之前，读到的恒是最新值。
  useLayoutEffect(() => {
    sendingRef.current = sending;
  }, [sending]);
  useLayoutEffect(() => {
    onSendRef.current = onSend;
  }, [onSend]);
  useLayoutEffect(() => {
    threadRef.current = threadId;
  }, [threadId]);
  useLayoutEffect(() => {
    initialDraftRef.current = initialDraft;
  }, [initialDraft]);

  // 后端草稿节流：1s debounce + 切 Thread/卸载/pagehide 时刷一次；失败静默下次重试。
  // 内存 tailDrafts 照旧即时存（切 Thread 不丢），后端只存可重载形态（见 toPersistableDoc）。
  // 写通道串行化在 tailDrafts 模块单例 persistThreadDraft：节流 PUT、切走刷盘、发送成功清空
  // 都走同一队列，清空永远排在文本之后，文本 PUT 不会后落盘复活（Cmd+Enter 残留主因）。
  const draftTimer = useRef<number | null>(null);
  const clearDraftTimer = useCallback(() => {
    if (draftTimer.current !== null) {
      window.clearTimeout(draftTimer.current);
      draftTimer.current = null;
    }
  }, []);
  const persistNow = useCallback(
    (tid: string, doc: Doc | undefined) => {
      void persistThreadDraft(tid, doc);
    },
    [],
  );
  // 内存+后端一起刷一次（卸载 flush 与发送失败恢复共用）：调用方保留各自 try/catch 与日志 tag。
  const flushDraft = useCallback(
    (tid: string, doc: Doc) => {
      tailDrafts.save(tid, doc);
      clearDraftTimer();
      persistNow(tid, doc);
    },
    [clearDraftTimer, persistNow],
  );
  const scheduleBackendDraft = useCallback(
    (doc: Doc | undefined) => {
      const tid = threadRef.current;
      if (!tid) return;
      if (draftTimer.current !== null) window.clearTimeout(draftTimer.current);
      draftTimer.current = window.setTimeout(() => {
        draftTimer.current = null;
        persistNow(tid, doc);
      }, 1000);
    },
    [persistNow],
  );

  // 按键即乐观清空，发送成功的确认只决定后端草稿：成功排清空 PUT，失败用快照恢复。
  // 后端全量补拉可能带回发送前的陈旧 draft（prompt 前已在途的文本 PUT 落在 prompt
  // 清空之后、前端清空 PUT 之前）：按键即记 tid，已开写（onUpdate 见实质内容）前一律
  // 忽略该 thread 的后端装回，并顺手再排一次清空把陈旧文本洗掉；换 thread 按 tid 自然失效。
  const sentSuppressRef = useRef<string | null>(null);
  // 发送飞行守卫：与「陈旧草稿 suppress」生命周期不同——用户一开写 suppress 就清，
  // 但资源回收必须撑到 onSend 结算，否则飞行期第 2 次变更就会 revoke 快照里待重试图片的 blob URL。
  const sendFlightRef = useRef<string | null>(null);
  // IME 组合态：组词期按键属输入法而非产品交互（Safari 事件乱序、Android Chrome 抑制
  // composition 期 Enter 都靠这条兜底）；组词中间态也不喂斜杠过滤，免得拼音串抖动菜单。
  const composingRef = useRef(false);

  // 图片本地上传资源（原文件供重试 + 预览 URL）按 pid 存全局 tailDrafts（带所属 thread），
  // 切 Thread 不释放，草稿才能连图片一起装回来。
  const editorRef = useRef<ReturnType<typeof useEditor>>(null);

  // 斜杠命令补全：只读列表，后端展开。首个非空文本块以 / 开头才弹。
  // 带 thread 快照存：切 Thread 后旧 thread 的列表渲染期派生为空，不在 effect 里同步清零
  //（set-state-in-effect）；refreshSlash 的 setCmds 同理带 tid。
  const [cmdsSnap, setCmdsSnap] = useState<{ tid: string; list: CommandInfo[] }>({ tid: "", list: [] });
  const cmds = cmdsSnap.tid === threadId ? cmdsSnap.list : EMPTY_CMDS;
  const setCmds = useCallback(
    (tid: string, list: CommandInfo[]) => setCmdsSnap({ tid, list }),
    [],
  );
  // 切 Thread 时关下拉：渲染期派生（快照带 tid，对不上即关），不在 effect 里同步清零。
  const [slashOpenSnap, setSlashOpenSnap] = useState<{ tid: string; open: boolean }>({ tid: "", open: false });
  const slashOpen = slashOpenSnap.tid === threadId ? slashOpenSnap.open : false;
  const setSlashOpen = useCallback(
    (open: boolean) => setSlashOpenSnap({ tid: threadId, open }),
    [threadId],
  );
  const slashOpenRef = useRef(false);
  const [slashQuery, setSlashQuery] = useState("");
  const [slashIdx, setSlashIdx] = useState(0);
  // 鼠标悬停项：浮条显示完整 /name — description；只在离开菜单时清空，项间移动直接换内容不闪。
  const [slashHover, setSlashHover] = useState<number | null>(null);
  // 空文档显 placeholder（onUpdate 里算；swapDoc 装回静默不发 update，装回后须显式 recompute 一次）。
  const [isEmptyDoc, setIsEmptyDoc] = useState(true);
  const recompute = useCallback((doc: Doc | undefined) => {
    setIsEmptyDoc(!doc || !hasBlocks(doc));
  }, []);
  // 面板默认锚在编辑行上方；上方放不下且下方空间更大时翻转到编辑行下方（.is-below），
  // 菜单限高也按所在侧可用空间算，避免被 .scroll 上/下沿裁剪。量测在下方 placement effect。
  const [slashBelow, setSlashBelow] = useState(false);
  const [slashMenuMaxH, setSlashMenuMaxH] = useState<number | null>(null);
  const slashBelowRef = useRef(false);
  const slashMenuMaxHRef = useRef<number | null>(null);
  // 落位会话锁：打开瞬间定侧后整段会话不翻转（防打字过滤使菜单变矮又翻回上方、再被裁剪），关面板时解除。
  const slashPlacedRef = useRef(false);
  const editorSlotRef = useRef<HTMLDivElement>(null);
  const slashPopoverRef = useRef<HTMLDivElement>(null);
  // /compact + 空格：下拉/补全切到二级子命令（soft / snapshot），而非顶层命令名。
  const [compactMode, setCompactMode] = useState(false);
  useEffect(() => {
    if (!threadId) return;
    let alive = true;
    listCommands(threadId)
      .then((list) => {
        if (alive) setCmdsSnap({ tid: threadId, list });
      })
      .catch((e) => {
        log.warn("input.commands_load_failed", "斜杠命令列表加载失败 thread=" + threadId, e);
        if (alive) setCmdsSnap({ tid: threadId, list: [] });
      });
    return () => {
      alive = false;
    };
  }, [threadId]);

  const refreshSlash = useCallback(
    (text: string) => {
      setSlashHover(null);
      // closed→open 翻转瞬间重拉一次：Thread 中新建 .md 后下次按 / 就能看到新命令；
      // 打开状态下继续打字不重拉。threadRef 取最新 thread，切 Thread 后旧请求不回写。
      const openSlash = () => {
        if (!slashOpenRef.current) {
          slashOpenRef.current = true;
          const tid = threadRef.current;
          if (tid) {
            listCommands(tid)
              .then((list) => {
                if (threadRef.current === tid) setCmds(tid, list);
              })
              .catch((e) => {
                log.warn("input.commands_refresh_failed", "斜杠命令列表刷新失败 thread=" + tid, e);
                // 拉取失败保持旧列表不动
              });
          }
        }
        setSlashOpen(true);
      };
      // /compact + 空格（大小写不敏感）切二级：arg 可为空，尾部空格也算进入该态。
      const cm = /^\s*\/compact\s+(\S*)\s*$/i.exec(text);
      if (cm) {
        setCompactMode(true);
        setSlashQuery(cm[1] ?? "");
        setSlashIdx(0);
        openSlash();
        return;
      }
      setCompactMode(false);
      const m = /^\s*\/([A-Za-z0-9_-]*)/.exec(text);
      if (!m || cmds.length === 0) {
        setSlashOpen(false);
        return;
      }
      setSlashQuery(m[1] ?? "");
      setSlashIdx(0);
      openSlash();
    },
    [cmds, setCmds, setSlashOpen],
  );

  // 编辑器回调只吃首渲闭包，refreshSlash 依赖 cmds 会变、直接捕获会 stale 成空列表；
  // 同 submitRef 式经 ref 取最新。
  const refreshSlashRef = useRef(refreshSlash);
  useLayoutEffect(() => {
    refreshSlashRef.current = refreshSlash;
  }, [refreshSlash]);

  const completeSlash = useCallback(
    (name: string) => {
      const ed = editorRef.current;
      if (!ed) return;
      // 定位首个非空文本节点里的 /：二级态只换参数段（保留 "/compact " 前缀和命令头大小写，
      // 补小写参数），其余换命令名本体、保留后半 args。
      let slashPos = -1;
      let slashText = "";
      ed.state.doc.descendants((node, pos) => {
        if (slashPos >= 0) return false;
        if (!node.isText || !node.text) return true;
        if (node.text.trim() === "") return true;
        const idx = node.text.indexOf("/");
        if (idx < 0) return true;
        if (node.text.slice(0, idx).trim() !== "") return false;
        slashPos = pos + idx;
        slashText = node.text.slice(idx);
        return false;
      });
      if (slashPos < 0) return;
      const compact = /^\/compact\s+(\S*)\s*$/i.exec(slashText);
      let from = slashPos;
      let to: number;
      let insert: string;
      if (compact) {
        const ws = /^\/compact\s+/i.exec(slashText);
        from = slashPos + (ws ? ws[0].length : slashText.length);
        to = slashPos + slashText.length;
        insert = name.toLowerCase();
      } else {
        const mm = /^[A-Za-z0-9_-]*/.exec(slashText.slice(1));
        to = slashPos + 1 + (mm ? mm[0].length : 0);
        insert = `/${name}`;
      }
      ed.view.dispatch(ed.state.tr.replaceWith(from, to, ed.schema.text(insert)));
      ed.commands.focus();
      setSlashOpen(false);
    },
    [setSlashOpen],
  );

  // 按 pid 改图片节点属性：该 thread 仍是当前文档就改编辑器节点，否则补写它的草稿 JSON
  //（切走后上传才回来）。两处都找不到（节点已删/草稿已丢）返回 false。
  // 补写内存草稿后顺手刷一次后端（该 thread 编辑器不在前台，无 onUpdate 节流兜底）。
  const applyAttrs = useCallback((tid: string, pid: number, attrs: Record<string, unknown>): boolean => {
    if (tid === threadRef.current) {
      const ed = editorRef.current;
      if (ed) {
        let found = false;
        ed.state.doc.descendants((node, pos) => {
          if (found) return false;
          if (node.type.name === "image" && node.attrs.pid === pid) {
            ed.view.dispatch(ed.state.tr.setNodeMarkup(pos, undefined, { ...node.attrs, ...attrs }));
            found = true;
            return false;
          }
          return true;
        });
        if (found) return true;
      }
    }
    const ok = tailDrafts.patch(tid, pid, attrs);
    if (ok) persistNow(tid, tailDrafts.load(tid));
    return ok;
  }, [persistNow]);

  const uploadOne = useCallback(
    async (pid: number) => {
      const res = tailDrafts.getRes(pid);
      if (!res) return;
      const tid = res.threadId;
      applyAttrs(tid, pid, { uploading: true, error: null });
      try {
        const up = await uploadAttachment(tid, res.file);
        const remote = up.url || attachmentUrl(tid, up.attId);
        applyAttrs(tid, pid, { src: remote, attId: up.attId, uploading: false, error: null });
        // 节点 src 已换远端：本地预览不再需要，不论节点/草稿还在不在都释放。
        tailDrafts.dropRes(pid);
      } catch (e) {
        log.warn("input.attachment_upload_failed", "附件上传失败 tid=" + tid, e);
        const msg = e instanceof Error ? e.message : String(e ?? "上传失败");
        applyAttrs(tid, pid, { uploading: false, error: msg });
        // 失败保留资源，重试入口还在。
      }
    },
    [applyAttrs],
  );

  const retryValue = useMemo(() => ({ retry: (pid: number) => void uploadOne(pid) }), [uploadOne]);

  // 斜杠下拉的过滤与键盘索引：state 作渲染，ref 供 ProseMirror 回调读新鲜值。
  // /compact + 空格时顶层命令换成二级子命令，同样按已输 arg 前缀过滤。
  const activeCmds = compactMode ? COMPACT_SUBCOMMANDS : cmds;
  const filteredCmds = useMemo(() => {
    const q = slashQuery.toLowerCase();
    const list = q === "" ? activeCmds : activeCmds.filter((c) => c.name.toLowerCase().startsWith(q));
    return list.slice(0, 8);
  }, [activeCmds, slashQuery]);
  const labelOf = (c: CommandInfo) => (compactMode ? `/compact ${c.name}` : `/${c.name}`);
  // 行内 ghost 取过滤首项的「剩余后缀 + 说明缩写」（/ne → w 新建同 Branch Thread）。
  const ghostItem = slashOpen ? filteredCmds[0] : undefined;
  const ghostSuffix = ghostItem ? ghostItem.name.slice(slashQuery.length) : "";
  const ghostDesc = ghostItem?.description ?? "";
  const ghostSigRef = useRef("");
  const slashIdxRef = useRef(0);
  const filteredCmdsRef = useRef<CommandInfo[]>([]);
  useEffect(() => {
    slashOpenRef.current = slashOpen;
  }, [slashOpen]);
  // 越界渲染期钳回 0，不用 effect 同步清零（set-state-in-effect）；ref 同步钳后的值供键盘回调读。
  const clampedSlashIdx = slashIdx >= filteredCmds.length ? 0 : slashIdx;
  useEffect(() => {
    slashIdxRef.current = clampedSlashIdx;
  }, [clampedSlashIdx]);
  useEffect(() => {
    filteredCmdsRef.current = filteredCmds;
  }, [filteredCmds]);

  const addFiles = useCallback(
    (files: File[]) => {
      const ed = editorRef.current;
      if (!ed || files.length === 0 || sendingRef.current) return;
      for (const file of files) {
        const pid = nextTailPid();
        const url = URL.createObjectURL(file);
        tailDrafts.addRes(pid, threadRef.current, file, url);
        ed.chain()
          .focus()
          .insertContent({ type: "image", attrs: { src: url, pid, uploading: true, attId: null, error: null } })
          .run();
        void uploadOne(pid);
        // 光标停在图片后：空输入/段尾粘贴时 insertContent 给的是图片 NodeSelection
        // （或段间的 GapCursor），直接打字（含空格）会替换选区删图；连粘时下一张
        // insertContent 也会按该选区替换掉上一张。故逐张把光标落进图片后的
        // 可打字段落：已有后段就进它的开头，没有就在图后补空段落再落光标。
        // 补段时位置必须按新文档算（tr.doc），拿旧文档 resolve 会越界抛错、
        // 事务发不出去等于没改。
        const view = ed.view;
        const sel = view.state.selection;
        const afterImage = sel instanceof NodeSelection && sel.node.type.name === "image" ? sel.to : sel.head;
        const $after = view.state.doc.resolve(afterImage);
        if (!$after.parent.inlineContent) {
          if ($after.nodeAfter?.isTextblock) {
            view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, afterImage + 1)));
          } else {
            const para = view.state.schema.nodes.paragraph;
            if (para) {
              const tr = view.state.tr.insert(afterImage, para.create());
              tr.setSelection(TextSelection.create(tr.doc, afterImage + 1));
              view.dispatch(tr);
            }
          }
        }
      }
    },
    [uploadOne],
  );

  const submit = useCallback(async () => {
    const ed = editorRef.current;
    if (!ed || sendingRef.current) return;
    const raw = ed.getJSON() as unknown as Doc;
    const content = Array.isArray(raw.content) ? raw.content : [];
    const blocks: PromptBlock[] = [];
    for (const n of content) {
      if (n.type === "paragraph") {
        const text = paragraphText(n);
        if (text) blocks.push({ kind: "text", text });
      } else if (n.type === "image") {
        const a = n.attrs ?? {};
        // 任一 image 节点 uploading=true 即禁发，直接 return（等传完再按）。
        if (a.uploading) return;
        if (typeof a.attId === "string" && a.attId) blocks.push({ kind: "image", imageId: a.attId });
        // 无 attId 的（失败未重试）跳过，不拦整单。
      }
    }
    if (blocks.length === 0) return;
    // 乐观清空：按键即清编辑器，一闪窗口直接消掉；后端以 onSend 结果为准。
    const tid = threadRef.current;
    // 快照复用首次取档 raw（不再二次 getJSON）：raw 已在函数头取到，取档失败走不到这里，
    // 失败恢复快照恒可用；此处无单独 try 是刻意的失败隔离——二次取档失败曾静默丢恢复快照。
    const snapshot = raw;
    // 先记 suppress：飞行中的全量补拉带回陈旧 draft 不再装回编辑器（见同 thread effect）。
    sentSuppressRef.current = tid;
    sendFlightRef.current = tid;
    clearDraftTimer();
    if (!ed.isDestroyed) {
      ed.commands.clearContent();
      ed.commands.focus();
    }
    // clearContent 经 onUpdate 排了一个空文档 debounce，直接取消；后端写下面按成败显式排。
    clearDraftTimer();
    let ok = false;
    try {
      ok = await onSendRef.current(blocks);
    } catch (e) {
      log.warn("input.send_threw", "发送回调异常抛出 tid=" + tid, e);
      ok = false;
    }
    if (!ok) {
      // 失败恢复：还在同 thread 就把快照装回编辑器；发送期间切走了就把快照写回该 thread 的内存+后端，切回来接得上。
      // suppress 留到装回后才解除：飞行/恢复期文档可能暂空或只有刚开写的内容，此期 gc 会 revoke
      // 快照图片的 blob URL，装回即裂图、重试也取不到 File；swapDoc 整表重建不压 undo 历史
      // （setContent 会让 ⌘Z 回滚出重复内容），且不发 update，故装回后手动 recompute 并重排
      // 后端草稿 PUT，补齐旧 setContent 经 onUpdate 的副作用。
      if (snapshot && hasBlocks(snapshot)) {
        if (!ed.isDestroyed && threadRef.current === tid) {
          swapDoc(ed, snapshot);
          recompute(snapshot);
          scheduleBackendDraft(snapshot);
          ed.commands.focus();
        } else {
          flushDraft(tid, snapshot);
        }
      }
      if (sentSuppressRef.current === tid) sentSuppressRef.current = null;
      if (sendFlightRef.current === tid) sendFlightRef.current = null;
      return;
    }
    // 成功：飞行中用户又打了字（编辑器非空）则不动后端，debounce 会存新字；
    // 仍空才丢内存草稿并排清空 PUT（串行队列里跟在节流文本 PUT 之后），把陈旧文本洗掉。
    // 发送期间切走了（ed 已销毁）照清旧 thread 草稿。
    try {
      const cur = ed.isDestroyed ? null : (ed.getJSON() as unknown as Doc);
      if (cur && hasBlocks(cur)) {
        if (sentSuppressRef.current === tid) sentSuppressRef.current = null;
        if (sendFlightRef.current === tid) sendFlightRef.current = null;
        return;
      }
    } catch (e) {
      log.warn("input.post_send_check_failed", "发送后空文档检查取档失败，按仍空继续清草稿 tid=" + tid, e);
      // 取档失败按仍空处理，继续清
    }
    tailDrafts.drop(tid);
    persistNow(tid, undefined);
    if (sendFlightRef.current === tid) sendFlightRef.current = null;
  }, [clearDraftTimer, flushDraft, persistNow, recompute, scheduleBackendDraft]);

  // 编辑器键盘回调只在 commit 后触发，ref 在 layout effect 里同步最新 submit 即可（不在 render 期写 ref）。
  const submitRef = useRef(submit);
  useLayoutEffect(() => {
    submitRef.current = submit;
  }, [submit]);

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        // 输入位只收纯文本段落+图片块：标题/引用/代码/表格全禁，
        // 历史渲染走 react-markdown，不走编辑器 schema。
        heading: false,
        blockquote: false,
        codeBlock: false,
        horizontalRule: false,
        listItem: false,
        bulletList: false,
        orderedList: false,
        bold: false,
        code: false,
        italic: false,
        strike: false,
        underline: false,
        link: false,
        listKeymap: false,
      }),
      TailImage,
      SlashInlineGhost,
    ],
    content: "",
    editorProps: {
      attributes: { class: "tail-editor", "aria-label": "Thread 编辑器" },
      // 必须 return false：返回 true 会被 PM 视为已处理而跳过其自身组词收尾，输入法行为被打断。
      handleDOMEvents: {
        compositionstart: () => {
          composingRef.current = true;
          return false;
        },
        compositionend: () => {
          composingRef.current = false;
          // ProseMirror 只在组词结束时尚有 pending DOM 记录时才补派事务（leaveComposition），
          // 组词文本若已在组词期 flush 完，endComposition 仅 updateState 不派发 → onUpdate 不触发。
          // 延一拍补刷：等 PM 的同步/微任务 flush 落地后用 ref 读提交后的 getText()；
          // PM 若在 20ms 的 endComposition 再派发，onUpdate 以已清的 composingRef 再刷一次（同值幂等）。
          window.setTimeout(() => {
            const ed = editorRef.current;
            if (!ed || ed.isDestroyed) return;
            const first = ed.getText().split("\n").find((l) => l.trim() !== "") ?? "";
            refreshSlashRef.current(first);
          }, 0);
          return false;
        },
      },
      handleKeyDown: (view, event) => {
        // 组词期一律交还输入法：keyCode 229 是 IME 占用键盘的通用标记（Safari/Android 必备），
        // 只判 isComposing 会漏掉部分浏览器的乱序事件（如 Safari 先 compositionend 后 keydown）。
        if (event.isComposing || event.keyCode === 229) return false;
        if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
          event.preventDefault();
          submitRef.current();
          return true;
        }
        // 斜杠补全导航：开着才接管 Up/Down/Enter/Tab/→/Esc。
        if (slashOpenRef.current) {
          const list = filteredCmdsRef.current;
          if (event.key === "Escape") {
            event.preventDefault();
            setSlashOpen(false);
            return true;
          }
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            if (list.length > 0) {
              const d = event.key === "ArrowDown" ? 1 : -1;
              const next = (slashIdxRef.current + d + list.length) % list.length;
              slashIdxRef.current = next;
              setSlashIdx(next);
            }
            return true;
          }
          if ((event.key === "Enter" || event.key === "Tab" || event.key === "ArrowRight") && list.length > 0) {
            event.preventDefault();
            const pick = list[slashIdxRef.current] ?? list[0];
            if (pick) completeSlash(pick.name);
            return true;
          }
        }
        return false;
      },
      // 图片粘贴：有图即吞掉（return true，不进 ProseMirror），在光标处插图片节点；
      // 纯文本返回 false 走默认。
      handlePaste: (_view, event) => {
        const cd = event.clipboardData;
        if (!cd) return false;
        const imgs = collectImageFiles(cd);
        if (imgs.length === 0) return false;
        // sending 期禁用粘贴：吞掉但不收图。
        if (sendingRef.current) return true;
        event.preventDefault();
        addFiles(imgs);
        return true;
      },
      // 图片拖拽：同粘贴口径，有图吞掉落光标处；落点按坐标定，免得图总插在旧光标处。
      handleDrop: (view, event) => {
        const files = collectImageFiles(event.dataTransfer);
        if (files.length === 0) return false;
        if (sendingRef.current) return true;
        event.preventDefault();
        const hit = view.posAtCoords({ left: event.clientX, top: event.clientY });
        if (hit) view.dispatch(view.state.tr.setSelection(Selection.near(view.state.doc.resolve(hit.pos))));
        addFiles(files);
        return true;
      },
    },
  });

  useEffect(() => {
    editorRef.current = editor;
  }, [editor]);

  // 移动端新建后聚焦：编辑器就绪即把光标放到末尾，聚焦完回调消费防重抢。
  useEffect(() => {
    if (!autoFocus || !editor || editor.isDestroyed) return;
    editor.commands.focus("end");
    onAutoFocused?.();
  }, [autoFocus, editor, onAutoFocused]);

  // 把行内 ghost 数据写进插件：只发 meta 不改文档，不触发 onUpdate/refreshSlash。
  useEffect(() => {
    const ed = editorRef.current;
    if (!ed || ed.isDestroyed) return;
    const active = slashOpen && filteredCmds.length > 0;
    const suffix = active ? ghostSuffix : "";
    const desc = active ? ghostDesc : "";
    const sig = `${threadId}\u0000${suffix}\u0000${desc}`;
    if (ghostSigRef.current === sig) return;
    ghostSigRef.current = sig;
    ed.view.dispatch(ed.state.tr.setMeta(slashGhostKey, { suffix, desc }));
  }, [editor, threadId, slashOpen, filteredCmds.length, ghostSuffix, ghostDesc]);

  // 删除块的 GC：Backspace/× 使节点离文档后释放其 objectURL 与 File（发送飞行期 clearContent 例外，见下方飞行守卫）。
  // 每次文档变化顺手 1s 节流刷一次后端（切 Thread/卸载/pagehide 时再立即刷一次）。
  useEffect(() => {
    if (!editor) return;
    const onUpdate = () => {
      const live = new Set<number>();
      editor.state.doc.descendants((node) => {
        if (node.type.name === "image" && typeof node.attrs.pid === "number") live.add(node.attrs.pid as number);
      });
      // 发送飞行/恢复期绝不 gc：clearContent 后文档暂空，gc 会把快照里
      // 上传失败待重试图片的 blob URL revoke 掉，失败装回即裂图且重试取不到 File。
      // 两个 ref 语义不同必须解耦：sentSuppressRef 只管「陈旧后端草稿别装回」，用户一开写
      // （下方 hasBlocks）就清；sendFlightRef 只管「在途快照资源别回收」，撑到 onSend
      // 结算才清。若共用一个 ref，飞行期第 1 次变更清掉 suppress、第 2 次就会误 revoke。
      if (sendFlightRef.current !== threadRef.current && sentSuppressRef.current !== threadRef.current) tailDrafts.gc(threadRef.current, live);
      let cur: Doc | undefined;
      try {
        cur = editor.getJSON() as unknown as Doc;
        // 用户已开写（实质内容）：发送后的 suppress 解除，后端装回恢复正常。
        if (hasBlocks(cur)) sentSuppressRef.current = null;
      } catch (e) {
        log.warn("input.suppress_check_failed", "发送抑制判断取档失败，已跳过本次判断", e);
        // 取档失败跳过 suppress 判断
      }
      if (cur) recompute(cur);
      const full = editor.getText();
      const first = full.split("\n").find((l) => l.trim() !== "") ?? "";
      // 组词中间态是拼音串不是命令前缀，喂给斜杠过滤会逐帧抖动菜单；组词结束的那次 update 再恢复。
      if (!composingRef.current) refreshSlash(first);
      try {
        // 复用上方已取 cur，不再二次 getJSON；cur 为空即上方取档失败，本次节流跳过。
        if (cur) scheduleBackendDraft(cur);
      } catch (e) {
        log.warn("input.draft_schedule_failed", "草稿节流取档失败，跳过本次节流 thread=" + threadRef.current, e);
        // 取档失败跳过本次节流
      }
    };
    onUpdate();
    editor.on("update", onUpdate);
    return () => {
      editor.off("update", onUpdate);
    };
  }, [editor, refreshSlash, scheduleBackendDraft, recompute]);

  // 切 Thread 不清输入：先把当前文档按 threadId 存草稿（内存+后端各刷一次），
  // 再把目标 Thread 的草稿装回来（内存优先，后端兜底刷新/重启恢复）。
  // 记 (thread, editor) 对：编辑器实例换了（dev 重挂载重建）也要重装草稿，否则内容看着丢。
  // 后端迟到（getThread 比编辑器挂载晚）且编辑器仍空时也装一次；已开写不再覆盖。
  const last = useRef<{ thread: string | null; editor: TailEditor | null }>({ thread: null, editor: null });
  useEffect(() => {
    if (!editor) return;
    const prev = last.current;
    if (prev.thread === threadId && prev.editor === editor) {
      if (tailDrafts.load(threadId)) return;
      try {
        const cur = editor.getJSON() as unknown as Doc;
        if (hasBlocks(cur)) return;
      } catch (e) {
        log.warn("input.draft_restore_check_failed", "草稿恢复前检查取档失败，跳过本次恢复 thread=" + threadId, e);
        return;
      }
      // 发送后 suppress 期：全量补拉的陈旧 draft 不装回，顺手再排一次清空洗掉它。
      if (sentSuppressRef.current === threadId) {
        try {
          const stale = sanitizeLoadedDraft(initialDraftRef.current, threadId);
          if (stale) persistNow(threadId, undefined);
        } catch (e) {
          log.warn("input.stale_draft_clear_failed", "陈旧草稿清理失败 thread=" + threadId, e);
          // 取档失败跳过补清
        }
        return;
      }
      const backend = sanitizeLoadedDraft(initialDraftRef.current, threadId);
      if (backend) {
        swapDoc(editor, backend);
        recompute(backend);
      }
      return;
    }
    // 切 Thread 存档走卸载 flush（下方 pagehide/卸载 effect）：App 按 threadId 整块重挂，
    // 旧 TailInput 先卸载刷盘，这里不再同实例换 Thread 分支存档（死分支）。
    last.current = { thread: threadId, editor };
    const mem = tailDrafts.load(threadId);
    if (mem) {
      const stripped = stripDocMarks(mem);
      swapDoc(editor, stripped);
      recompute(stripped);
    } else if (sentSuppressRef.current === threadId) {
      // 发送后 suppress 期：重挂载也不装回陈旧 draft，顺手再排一次清空洗掉它。
      try {
        if (sanitizeLoadedDraft(initialDraftRef.current, threadId)) persistNow(threadId, undefined);
      } catch (e) {
        log.warn("input.stale_draft_clear_failed", "重挂载时陈旧草稿清理失败 thread=" + threadId, e);
        // 取档失败跳过补清
      }
    } else {
      const backend = sanitizeLoadedDraft(initialDraftRef.current, threadId);
      swapDoc(editor, backend);
      recompute(backend);
    }
  }, [threadId, editor, initialDraft, persistNow, recompute]);

  // 卸载/pagehide 前刷一次后端（切到空态再回来仍接得上；刷新/关页把最后一秒也带上）。
  // 本地图片 URL 不释放，草稿可能再装回来。
  useEffect(() => {
    const flushMemAndBackend = () => {
      const ed = editorRef.current;
      const tid = last.current.thread ?? threadRef.current;
      if (!ed || !tid || ed.isDestroyed) return;
      try {
        const doc = ed.getJSON() as unknown as Doc;
        flushDraft(tid, doc);
      } catch (e) {
        log.warn("input.draft_flush_failed", "卸载/pagehide 刷草稿失败 tid=" + tid, e);
        // 编辑器已销毁则放弃存档
      }
    };
    const onPageHide = () => flushMemAndBackend();
    window.addEventListener("pagehide", onPageHide);
    return () => {
      window.removeEventListener("pagehide", onPageHide);
      flushMemAndBackend();
    };
  }, [flushDraft]);

  // 尾块空白点击聚焦：ProseMirror 内容区内的点击交由编辑器自身定位，
  // 只有点到块内空白（尾块撑满后的剩余区域）才把光标放到末尾。
  const handleWrapClick = (e: MouseEvent<HTMLDivElement>) => {
    if (!editor) return;
    const t = e.target as HTMLElement | null;
    if (t && typeof t.closest === "function" && t.closest(".ProseMirror")) return;
    editor.commands.focus("end");
  };

  // 悬浮条取当前 hover 项的完整描述；行内 ghost 已改由 ProseMirror widget 贴光标渲染。
  const hoverCmd = slashHover !== null ? filteredCmds[slashHover] : undefined;

  // 面板落位：以编辑行 rect 对 .scroll 视口（无滚动容器时对窗口）的上下可用空间比，
  // 需要高度 = 菜单自然高（scrollHeight 不受当前限高影响，防限高→误判够高→解除限高振荡）
  // + 悬停条预留（打开时 hover 多半未出现，按至少一行预留，hover 后直接按实际高缩限高）+ 6px 间距；
  // 上方放不下且下方更宽才翻到下方。打开瞬间定侧后会话锁死整段不翻转——打字过滤会让菜单
  // 由满高变一两项，若每键重判就会上方/下方来回跳还会迎头撞回被裁剪的上沿；会话中只重算
  // 限高（选中侧空间减悬停条实际高/间距/8px 边距，钳 [64, 240]），关面板在下方 effect 解除锁。
  // useLayoutEffect 量测在绘制前纠正，无闪烁；打字（slashQuery 变）、hover 项变都重测限高，
  // resize / 滚动由监听补测（编辑行被滚出/滚入视口时可用空间会变，但不换侧）。
  const measureSlashPlacement = useCallback(() => {
    const slot = editorSlotRef.current;
    const pop = slashPopoverRef.current;
    if (!slot || !pop) return;
    const menu = pop.querySelector<HTMLElement>(".slash-menu");
    if (!menu) return;
    const anchor = slot.getBoundingClientRect();
    const scroller = slot.closest(".scroll");
    const bound = scroller ? scroller.getBoundingClientRect() : null;
    const topBound = bound ? bound.top : 0;
    const bottomBound = bound ? bound.bottom : window.innerHeight;
    const tip = pop.querySelector<HTMLElement>(".slash-hover-tip");
    const tipH = tip ? tip.offsetHeight + 4 : 0;
    const menuNatural = Math.min(240, menu.scrollHeight + (menu.offsetHeight - menu.clientHeight));
    const spaceAbove = anchor.top - topBound;
    const spaceBelow = bottomBound - anchor.bottom;
    // 首次打开定侧（悬停条按实际高与一行预留取大算需要高），之后会话锁死只跟限高不换侧。
    let below = slashBelowRef.current;
    if (!slashPlacedRef.current) {
      const needed = menuNatural + Math.max(tipH, 36) + 6;
      below = spaceAbove < needed + 8 && spaceBelow > spaceAbove;
      slashPlacedRef.current = true;
    }
    const avail = (below ? spaceBelow : spaceAbove) - tipH - 6 - 8;
    const maxH = Math.round(Math.min(240, Math.max(64, avail)));
    if (slashBelowRef.current !== below) {
      slashBelowRef.current = below;
      setSlashBelow(below);
    }
    if (slashMenuMaxHRef.current !== maxH) {
      slashMenuMaxHRef.current = maxH;
      setSlashMenuMaxH(maxH);
    }
  }, []);
  useLayoutEffect(() => {
    if (!slashOpen) {
      // 关面板解除落位锁并复位到默认上方：下次打开按新位置重新定侧（同一次打开内不跳）。
      slashPlacedRef.current = false;
      if (slashBelowRef.current) {
        slashBelowRef.current = false;
        setSlashBelow(false);
      }
      if (slashMenuMaxHRef.current !== null) {
        slashMenuMaxHRef.current = null;
        setSlashMenuMaxH(null);
      }
      return;
    }
    if (filteredCmds.length > 0) measureSlashPlacement();
  }, [slashOpen, filteredCmds, hoverCmd, slashQuery, measureSlashPlacement]);
  useEffect(() => {
    if (!slashOpen || filteredCmds.length === 0) return;
    window.addEventListener("resize", measureSlashPlacement);
    window.addEventListener("scroll", measureSlashPlacement, true);
    return () => {
      window.removeEventListener("resize", measureSlashPlacement);
      window.removeEventListener("scroll", measureSlashPlacement, true);
    };
  }, [slashOpen, filteredCmds.length, measureSlashPlacement]);

  return (
    <TailImageCtx.Provider value={retryValue}>
      <div className="tail-input" onClick={handleWrapClick}>
        <div className="tail-editor-slot" ref={editorSlotRef}>
          <EditorContent editor={editor} />
          {isEmptyDoc && (
            <div className="tail-placeholder" style={{ pointerEvents: "none" }} aria-hidden="true">
              描述任务，⌘↵ 发送，输入 / 看命令
            </div>
          )}
          {slashOpen && filteredCmds.length > 0 && (
            <div ref={slashPopoverRef} className={`slash-popover${slashBelow ? " is-below" : ""}`}>
              {hoverCmd && (
                <div className="slash-hover-tip">
                  {labelOf(hoverCmd)}
                  {hoverCmd.description ? ` — ${hoverCmd.description}` : ""}
                </div>
              )}
              <div
                className="slash-menu"
                role="listbox"
                aria-label="斜杠命令"
                onMouseLeave={() => setSlashHover(null)}
                style={slashMenuMaxH !== null ? { maxHeight: slashMenuMaxH } : undefined}
              >
                {filteredCmds.map((c, i) => (
                  <button
                    key={c.name}
                    role="option"
                    aria-selected={i === clampedSlashIdx}
                    className={`slash-item${i === clampedSlashIdx ? " is-active" : ""}`}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => completeSlash(c.name)}
                    onMouseEnter={() => {
                      slashIdxRef.current = i;
                      setSlashIdx(i);
                      setSlashHover(i);
                    }}
                    title={c.description ?? ""}
                  >
                    <code>{labelOf(c)}</code>
                    {c.description && <span className="slash-desc">{c.description}</span>}
                  </button>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>
    </TailImageCtx.Provider>
  );
}
