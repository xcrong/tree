import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { Extension, type Content } from "@tiptap/core";
import { EditorContent, ReactRenderer, useEditor } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import { Placeholder } from "@tiptap/extensions";
import Suggestion, { exitSuggestion, type SuggestionProps } from "@tiptap/suggestion";
import { NodeSelection, Selection, TextSelection } from "@tiptap/pm/state";
import { attachmentUrl, listCommands, uploadAttachment, type PromptBlock } from "../api/client";
import type { CommandInfo } from "../types";
import { log } from "../log";
import { appendTextNodes, blockToPromptText, hasBlocks, persistThreadDraft, sanitizeDocMarks, tailDrafts, type Doc } from "./tailDrafts";
import { registerTailInsert } from "./tailInsert";
import { normalizePasteText, shouldFencePaste } from "./pasteFence";
import { inputHistory, textToDoc } from "./inputHistory";
import { moveSelectedImage } from "./imageMove";
import SlashMenu, { slashSuggestionKey, type SlashMenuHandle } from "./SlashMenu";
import { createFileSuggestionExtension, fileSuggestionKey } from "./FileMenu";
import { Icon } from "./icons";
import { resolveSlashItems, sliceSlashRange, type SlashItem } from "./slashItems";
import { countChars, estimateTokens, formatStats, isOverWarn } from "./textStats";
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
// （短文本走默认），在光标处插入图片节点，后台上传成功后按 pid 原位换 remoteUrl。
// 大段纯文本粘贴改落代码块节点（见 pasteFence 阈值）：编辑器里限高可滚动，
// 提交经 blockToPromptText 序列化成围栏 markdown，免得日志在尾框里铺成一堆行。
// 光标原生导航（含块间 Gapcursor，StarterKit 自带）；图片是块可 Backspace/× 删除；
// 上传中（任一 image 节点 uploading=true）禁发，直接 return 等传完；
// 提交按 editor.getJSON().content 原序组 blocks（空段落丢弃，失败未重试的图跳过）。
// 切 Thread 不清输入：内存按 threadId 存草稿（tailDrafts）即时切回；后端按 threadId 落盘兜底
// （1s 节流+切 Thread/卸载/pagehide 刷一次，刷新/重启后靠 initialDraft 装回来；只存文本+已上传图）；
// 本地 objectURL 只在发送成功、节点被删、或该 thread 草稿被丢弃时释放。
// 切走后才回来的上传回调改不到编辑器节点，转为补写该 thread 的草稿 JSON（内存+后端各刷一次）。

// 空命令列表单例：切 Thread 后派生的 cmds 用它，避免每 render 新 [] 波及 cmdsRef 同步与 items 读取。
const EMPTY_CMDS: CommandInfo[] = [];

// 无 hover 设备（手机/平板，软键盘没有 ⌘/Ctrl）才渲染发送钮：桌面端有 ⌘↵，多一个浮动钮反而突兀，
// 且桌面上不挂 DOM 就不多一个 Tab 焦点/读屏噪音。与 styles.css 的 @media (hover: none) 同口径。
// 取模块常量而非 hook：占位符文案烘进 Placeholder 扩展配置、改它要重建编辑器，而 hover 能力在
// 设备会话内基本不翻转（接上硬键盘的平板本来也有 ⌘↵ 可用），不值得为它引入动态重建。
const NO_HOVER_DEVICE = typeof window !== "undefined" && window.matchMedia("(hover: none)").matches;

type SlashSnap = { tid: string; active: boolean; query: string; items: SlashItem[] };

// @tiptap/suggestion 扩展工厂（模块级）：组件侧每次渲染只调一次拿扩展对象，
// 真正读 ref 都发生在编辑器回调里（items/onStart 等事务后时机），不在渲染期。
// placement top-start 贴光标上方（菜单常驻上方阅读口径），空间不足由插件 flip 自动翻到下方；
// allowSpaces+allowedPrefixes:null 是 /compact <参数> 进二级与任意行内位置触发的前提。
// mount() 定位的是 ReactRenderer wrapper，故 wrapper 挂 .slash-popover 类让量测含菜单尺寸
//（否则 wrapper 高度塌陷为 0，flip 判据全错）；SlashMenu 只出 hover 条 + 菜单片段。
function createSlashSuggestionExtension(deps: {
  // 传 getter 而非 ref 对象：读值都发生在插件回调里，构造期不碰 ref。
  getCmds: () => CommandInfo[];
  getThreadId: () => string;
  isExited: () => boolean;
  setExited: (value: boolean) => void;
  onSnapshot: (snap: SlashSnap) => void;
  onOpenRefresh: () => void;
}) {
  return Extension.create({
    name: "slashSuggestion",
    addProseMirrorPlugins() {
      return [
        Suggestion<SlashItem, SlashItem>({
          editor: this.editor,
          pluginKey: slashSuggestionKey,
          char: "/",
          allowSpaces: true,
          allowedPrefixes: null,
          startOfLine: false,
          // 代码块里的 / 是待提交的代码字面量，不是命令入口：消息只许在段落里触发，
          // 否则粘贴进来的路径/日志里随手一个 / 就会弹命令菜单还可能误替换代码。
          allow: ({ state, range }) => {
            const $from = state.doc.resolve(range.from);
            if ($from.parent.type.name !== "paragraph") return false;
            // @ 文件补全路径里的 / 不是斜杠命令入口：否则 @web/ 会同时激活两套建议，
            // 斜杠菜单（query 为空=全部命令）晚挂载盖在 @ 菜单上，还带行内 ghost 与二次 Esc。
            const before = $from.parent.textBetween(0, $from.parentOffset, "\n", "\n");
            const token = before.slice(Math.max(before.lastIndexOf(" "), before.lastIndexOf("\n")) + 1);
            return !token.startsWith("@");
          },
          placement: "top-start",
          offset: { mainAxis: 6 },
          // 任何文档变更都清掉 dismissed：选中 /compact 后打空格要能进二级（触发点位置不变，
          // 默认的 from 判等会一直保持 dismissed）；也让 Esc 后继续打字能重开菜单，与重写前一致。
          shouldResetDismissed: ({ transaction }) => transaction.docChanged,
          items: ({ query }) => resolveSlashItems(deps.getCmds(), query),
          command: ({ editor, range, props }) => {
            const r = sliceSlashRange(range, props);
            editor.chain().focus().insertContentAt(r, props.insert).run();
            // 插入的是纯文本仍匹配 / 触发符，不主动 exit 菜单会常驻并让二次 Enter 空转选中。
            exitSuggestion(editor.view, slashSuggestionKey);
          },
          render: () => {
            let component: ReactRenderer<SlashMenuHandle, SuggestionProps<SlashItem, SlashItem>> | null = null;
            let unmount: (() => void) | undefined;
            return {
              onStart: (props) => {
                component = new ReactRenderer(SlashMenu, {
                  props,
                  editor: props.editor,
                  className: "slash-popover",
                });
                // 传 onPosition 后插件不再自己写 style（内部直接 return），故这三件要自己补：
                // visibility 隐藏到定位完成防首帧闪在左上角；width 必须在 mount 前设好——首次
                // computePosition 是异步量测，写在回调里对首帧来说太晚，flip 会按错误的宽度判空间。
                // placement 写入 dataset 供 CSS 在 flip 到下方时把悬停条改挂菜单下沿。
                const el = component.element;
                el.style.visibility = "hidden";
                el.style.width = "max-content";
                unmount = props.mount(el, {
                  onPosition: ({ x, y, placement, strategy }) => {
                    el.style.position = strategy;
                    el.style.left = `${x}px`;
                    el.style.top = `${y}px`;
                    el.dataset.placement = placement;
                    el.style.visibility = "";
                  },
                });
                deps.onSnapshot({ tid: deps.getThreadId(), active: true, query: props.query, items: props.items });
                if (deps.isExited()) {
                  deps.setExited(false);
                  deps.onOpenRefresh();
                }
              },
              onUpdate: (props) => {
                component?.updateProps(props);
                deps.onSnapshot({ tid: deps.getThreadId(), active: true, query: props.query, items: props.items });
              },
              onExit: () => {
                unmount?.();
                component?.destroy();
                component = null;
                deps.setExited(true);
                deps.onSnapshot({ tid: deps.getThreadId(), active: false, query: "", items: [] });
              },
              onKeyDown: (props) => component?.ref?.onKeyDown(props) ?? false,
            };
          },
        }),
      ];
    },
  });
}

// 文档纯文本，供字数/token 统计：textBetween 的 leafText 传 "\n" 只是占位——图片节点、硬换行
// 都退化成空白，块分隔符同理，统计侧一并剔除，故图片节点的 src/attId 等 attrs 一个字符都进不来。
// 不走 editor.getText()：v3 会按 schema 上各节点的 toText 序列化，结果随扩展变动，
// 这里要的只是「人打出来的字」。
function docPlainText(ed: TailEditor): string {
  const doc = ed.state.doc;
  return doc.textBetween(0, doc.content.size, "\n", "\n");
}

export default function TailInput({
  threadId,
  sending,
  running = false,
  onSend,
  initialDraft,
  autoFocus = false,
  onAutoFocused,
}: {
  threadId: string;
  sending: boolean;
  /** Thread 正在跑（BlockStream 按 thread.status 传入）：发送钮标「转向」走 steer 打断当前 loop。 */
  running?: boolean;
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

  // 召回游标是实例态（重挂即重置，切回 Thread 从最新一条重新开始）：
  // recallIdx -1 = 未召回，0 = 最新一条，越大越旧；recalling 挡住装回引发的 onUpdate 清零。
  const recallIdxRef = useRef(-1);
  const recallingRef = useRef(false);

  // 图片本地上传资源（原文件供重试 + 预览 URL）按 pid 存全局 tailDrafts（带所属 thread），
  // 切 Thread 不释放，草稿才能连图片一起装回来。
  const editorRef = useRef<ReturnType<typeof useEditor>>(null);

  // 发送钮可用态与 hasBlocks 同口径：编辑器 update 时同步（见下方 onUpdate），
  // swapDoc 整表重建不发 update，故草稿装回/失败恢复后须显式 syncDocState 补一次。
  // 桌面端不渲染按钮，这路状态没人读，直接跳过 getJSON 省掉每次装回的一次整档序列化。
  const [hasContent, setHasContent] = useState(false);
  const syncHasContent = useCallback((doc?: Doc) => {
    if (!NO_HOVER_DEVICE) return;
    try {
      const cur = doc ?? (editorRef.current && !editorRef.current.isDestroyed ? (editorRef.current.getJSON() as unknown as Doc) : undefined);
      if (cur) setHasContent(hasBlocks(cur));
    } catch (e) {
      log.warn("input.send_ready_check_failed", "发送钮可用态检查取档失败，保持上次状态", e);
    }
  }, []);

  // 尾块下方的「N 字 · 约 M tokens」统计行：与发送钮可用态同源（都由文档现算），
  // 但它桌面端也要显示，故不走 hasContent 那路「非触屏跳过」的省算分支。
  // 存两个原始值而非一个对象：值没变时（只敲空格/只加空行）React 按 Object.is 直接跳过重渲染。
  const [statsLabel, setStatsLabel] = useState("");
  const [statsWarn, setStatsWarn] = useState(false);
  // 统计口径只此一处：onUpdate 与 swapDoc 后的显式补刷共用，免得两条路算出两个数。
  const applyStats = useCallback((text: string) => {
    const chars = countChars(text);
    const tokens = estimateTokens(text);
    // 没有可见字符（空文档、只剩图片）就整行不渲染：文案空串即 DOM 都不出，不留空占位。
    setStatsLabel(chars === 0 ? "" : formatStats(chars, tokens));
    setStatsWarn(isOverWarn(tokens));
  }, []);
  const syncStats = useCallback(() => {
    const ed = editorRef.current;
    if (!ed || ed.isDestroyed) return;
    applyStats(docPlainText(ed));
  }, [applyStats]);
  // 换档（草稿装回/失败恢复）走 swapDoc，整表重建不发 update：两路派生状态都得显式补刷一次，
  // 否则统计行还留着上一档的数字、发送钮停在旧的可用态。
  const syncDocState = useCallback(
    (doc?: Doc) => {
      syncHasContent(doc);
      syncStats();
    },
    [syncHasContent, syncStats],
  );

  // 斜杠命令补全：触发/过滤/定位全归 @tiptap/suggestion 插件，本组件只留命令表与行内 ghost 的数据源。
  // 命令表带 thread 快照存：切 Thread 后旧 thread 的列表渲染期派生为空，不在 effect 里同步清零
  //（set-state-in-effect）；菜单本身随编辑器重挂载销毁，无需再手写开合状态。
  const [cmdsSnap, setCmdsSnap] = useState<{ tid: string; list: CommandInfo[] }>({ tid: "", list: [] });
  const cmds = cmdsSnap.tid === threadId ? cmdsSnap.list : EMPTY_CMDS;
  // Suggestion 的 items 回调只在编辑器装配时绑定一次首渲闭包，命令表经 ref 读最新值防 stale 成空列表。
  const cmdsRef = useRef(cmds);
  useLayoutEffect(() => {
    cmdsRef.current = cmds;
  }, [cmds]);
  // 当前建议的 {query, items} 快照：行内 ghost 只吃首项，后缀/说明都从这里算，不再自维护过滤态。
  const [slashSnap, setSlashSnap] = useState<SlashSnap>({ tid: "", active: false, query: "", items: [] });
  // closed→open 重拉标记：上次已 exit（或初次）时 onStart 才重拉，打开状态下打字只过滤不重拉。
  const slashExitedRef = useRef(true);
  const ghostSigRef = useRef("");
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

  // closed→open 时重拉一次命令表：Thread 中新建 .md 后下次按 / 就能看到新命令；
  // 打开状态下继续打字不重拉。threadRef 取最新 thread，切 Thread 后旧请求不回写，
  // 拉取失败保持旧列表不动。
  const refreshSlashCommands = useCallback(() => {
    const tid = threadRef.current;
    if (!tid) return;
    listCommands(tid)
      .then((list) => {
        if (threadRef.current === tid) setCmdsSnap({ tid, list });
      })
      .catch((e) => {
        log.warn("input.commands_refresh_failed", "斜杠命令列表刷新失败 thread=" + tid, e);
      });
  }, []);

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
      if (n.type === "image") {
        const a = n.attrs ?? {};
        // 任一 image 节点 uploading=true 即禁发，直接 return（等传完再按）。
        if (a.uploading) return;
        if (typeof a.attId === "string" && a.attId) blocks.push({ kind: "image", imageId: a.attId });
        // 无 attId 的（失败未重试）跳过，不拦整单。
      } else {
        // 文本块统一经 blockToPromptText：段落原样、代码块围栏，空块回空串自然丢弃。
        const text = blockToPromptText(n);
        if (text) blocks.push({ kind: "text", text });
      }
    }
    if (blocks.length === 0) return;
    // 乐观清空：按键即清编辑器，一闪窗口直接消掉；后端以 onSend 结果为准。
    const tid = threadRef.current;
    // 历史召回只记文本部分（图片不参与）：在清空前入栈，连发同句由 InputHistory 去重。
    inputHistory.push(
      tid,
      blocks
        .filter((b) => b.kind === "text")
        .map((b) => b.text)
        .join("\n\n"),
    );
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
      // （setContent 会让 ⌘Z 回滚出重复内容），且不发 update，故装回后须手动重排
      // 后端草稿 PUT，补齐旧 setContent 经 onUpdate 的副作用。
      if (snapshot && hasBlocks(snapshot)) {
        if (!ed.isDestroyed && threadRef.current === tid) {
          swapDoc(ed, snapshot);
          syncDocState(snapshot);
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
  }, [clearDraftTimer, flushDraft, persistNow, scheduleBackendDraft, syncDocState]);

  // 编辑器键盘回调只在 commit 后触发，ref 在 layout effect 里同步最新 submit 即可（不在 render 期写 ref）。
  const submitRef = useRef(submit);
  useLayoutEffect(() => {
    submitRef.current = submit;
  }, [submit]);

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        // 输入位仍只收段落+图片块+代码块：标题/引用/列表等仍禁（块级结构会碎掉尾块拼接）；
        // 代码块放开仅为大段粘贴落地限高灰盒（粘贴拦截见下方），其序列化走围栏 markdown；
        // 行内 marks（bold/italic/strike/code/link）与 codeBlock 互不冲突（行内 mark vs 块节点），
        // 经 blockToPromptText 序列化成 markdown 落库，历史侧 react-markdown 本就渲染这套语法，故后端/消息区零改动。
        heading: false,
        blockquote: false,
        horizontalRule: false,
        listItem: false,
        bulletList: false,
        orderedList: false,
        underline: false,
        // 编辑期点链接不跳转（会把人带离输入框），只做识别/粘贴成链。
        link: { openOnClick: false, autolink: true, linkOnPaste: true },
        listKeymap: false,
      }),
      Placeholder.configure({
        placeholder: NO_HOVER_DEVICE ? "描述任务，点下方「发送」，输入 / 看命令" : "描述任务，⌘↵ 发送，输入 / 看命令",
        // 保持默认 showOnlyCurrent/includeChildren=false：只在光标所在空段落提示，多段空行不铺满。
      }),
      TailImage,
      SlashInlineGhost,
      // oxlint-disable-next-line react/refs -- getters 只在插件事务回调里读 ref，构造期不执行，分析器无法证明故定向放行
      createSlashSuggestionExtension({
        getCmds: () => cmdsRef.current,
        getThreadId: () => threadRef.current,
        isExited: () => slashExitedRef.current,
        setExited: (value) => {
          slashExitedRef.current = value;
        },
        onSnapshot: setSlashSnap,
        onOpenRefresh: refreshSlashCommands,
      }),
      // oxlint-disable-next-line react/refs -- 同上：threadRef 只在异步 items 回调里读，构造期不碰 ref
      createFileSuggestionExtension({
        getThreadId: () => threadRef.current,
      }),
    ],
    content: "",
    editorProps: {
      attributes: { class: "tail-editor", "aria-label": "Thread 编辑器" },
      handleKeyDown: (view, event) => {
        // 组词期一律交还输入法：keyCode 229 是 IME 占用键盘的通用标记（Safari/Android 必备），
        // 只判 isComposing 会漏掉部分浏览器的乱序事件（如 Safari 先 compositionend 后 keydown）。
        if (event.isComposing || event.keyCode === 229) return false;
        if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
          event.preventDefault();
          submitRef.current();
          return true;
        }
        // 历史召回排在 IME 守卫之后，且任一建议菜单（/ 命令、@ 文件）打开时直接放行给插件
        // （↑↓/Esc 归菜单导航，否则第一个菜单开着时按 ↑↓ 会被历史召回抢走）；
        // 这里只处理无修饰键、非发送中的 ↑↓/Esc，组词期已由首行守卫交还输入法。
        if (slashSuggestionKey.getState(view.state)?.active) return false;
        if (fileSuggestionKey.getState(view.state)?.active) return false;
        // 图片块键盘换位（Mac ⌘⌥↑↓ / 其它 Ctrl+Alt+↑↓）：只认显式选中的图片 NodeSelection，
        // 与相邻顶层块整块交换（attrs 原样，一按一步 undo）。排在 IME 守卫与两套建议菜单避让
        // 之后（菜单开着时不抢），排在历史召回之前——召回准入只认无修饰键的裸 ↑↓，带
        // meta/ctrl+alt 的组合本不会被它吃，前置只为把口径写死；到头（首/末块）吃键不派事务，
        // 免得落到浏览器默认行为。
        if ((event.metaKey || event.ctrlKey) && event.altKey && !event.shiftKey && (event.key === "ArrowUp" || event.key === "ArrowDown")) {
          const res = moveSelectedImage(view.state, event.key === "ArrowUp" ? "up" : "down");
          if (res) {
            event.preventDefault();
            if (res.tr) view.dispatch(res.tr);
            return true;
          }
        }
        if (!event.shiftKey && !event.altKey && !event.metaKey && !event.ctrlKey && !sendingRef.current) {
          const loadRecall = (doc: Doc): boolean => {
            const ed = editorRef.current;
            if (!ed || ed.isDestroyed) return false;
            // recalling 挡住 setContent 引发的 onUpdate 清零：装回本身不算手动编辑。
            recallingRef.current = true;
            ed.commands.setContent(doc as unknown as Content);
            ed.commands.focus("end");
            recallingRef.current = false;
            return true;
          };
          // 召回按「逻辑行」判据而非「文档首尾」：召回多行文本后最常见的动作就是在行内上下移动改字，
          // 若进入召回态就无条件劫持 ↑↓，改中间几行都做不到（shell 式取舍不适用于多行输入框）。
          // 单行条目没有 hardBreak/换行，末尾仍是首/末行，故连按逐条翻不受影响。
          // depth 0 是块间位置（NodeSelection/GapCursor），before/after 会抛 RangeError，先排除。
          const sel = view.state.selection;
          const $from = sel.$from;
          const parent = $from.parent;
          const atBlockEdge = sel.empty && $from.depth > 0;
          // 段落内的 hardBreak 与代码块内的 \n 都通过 leafText 还原成 "\n" 后判定。
          const onFirstLine = atBlockEdge && $from.before($from.depth) === 0 && !parent.textBetween(0, $from.parentOffset, "\n", "\n").includes("\n");
          const onLastLine =
            atBlockEdge &&
            $from.after($from.depth) === view.state.doc.content.size &&
            !parent.textBetween($from.parentOffset, parent.content.size, "\n", "\n").includes("\n");
          // 文档里有图片时禁止召回：整档替换会触发 onUpdate 的 gc 回收未发送图片的 blob URL，
          // 本地 File 也一并销毁，⌘Z 回来的只是死链。
          const hasImage = () => {
            let found = false;
            view.state.doc.descendants((n) => {
              if (n.type.name === "image") {
                found = true;
                return false;
              }
              return !found;
            });
            return found;
          };
          if (event.key === "ArrowUp") {
            if (!view.state.selection.empty || !onFirstLine || hasImage()) return false;
            const list = inputHistory.list(threadRef.current);
            const next = recallIdxRef.current + 1;
            // 越界放行默认行为（光标正常上移），已到最旧一条时不再吞键。
            if (next >= list.length) return false;
            const text = list[list.length - 1 - next];
            if (text === undefined) return false;
            // 索引等装回成功后再写：装回失败不消耗位置。
            if (!loadRecall(textToDoc(text))) return false;
            recallIdxRef.current = next;
            event.preventDefault();
            return true;
          }
          if (event.key === "ArrowDown") {
            if (!view.state.selection.empty || !onLastLine || recallIdxRef.current < 0 || hasImage()) return false;
            const list = inputHistory.list(threadRef.current);
            const next = recallIdxRef.current - 1;
            const text = next < 0 ? null : list[list.length - 1 - next];
            if (next >= 0 && text === undefined) return false;
            if (!loadRecall(text === null ? { type: "doc", content: [{ type: "paragraph" }] } : textToDoc(text))) return false;
            recallIdxRef.current = next;
            event.preventDefault();
            return true;
          }
          if (event.key === "Escape") {
            if (recallIdxRef.current < 0) return false;
            recallIdxRef.current = -1;
            event.preventDefault();
            return true;
          }
        }
        // 斜杠导航（↑↓/Enter/Tab/→/Esc）由建议插件的 render().onKeyDown 转发给 SlashMenu，
        // 本守卫只保 IME 与 Cmd/Ctrl+Enter 发送两条硬口径（插件侧另有组词/修饰键守卫呼应）。
        return false;
      },
      // 粘贴拦截：有图即吞掉（return true，不进 ProseMirror），在光标处插图片节点；
      // 大段纯文本改落代码块节点（见 pasteFence 阈值），短文本返回 false 走默认。
      handlePaste: (view, event) => {
        const cd = event.clipboardData;
        if (!cd) return false;
        const imgs = collectImageFiles(cd);
        if (imgs.length > 0) {
          // sending 期禁用图片粘贴：吞掉但不收图。
          if (sendingRef.current) return true;
          event.preventDefault();
          addFiles(imgs);
          return true;
        }
        const text = cd.getData("text/plain");
        if (!text || !shouldFencePaste(text)) return false;
        // sending 期大段文本同样吞掉不落块（与图片口径一致）；短文本已在上一行放行默认插入，不在此误吞。
        if (sendingRef.current) return true;
        // 已在代码块内续粘时直插原文：再围一层只会把内容关进嵌套灰盒。
        if (view.state.selection.$from.parent.type.name === "codeBlock") return false;
        const codeBlockType = view.state.schema.nodes.codeBlock;
        const paragraphType = view.state.schema.nodes.paragraph;
        if (!codeBlockType) return false;
        event.preventDefault();
        // 尾换行在灰盒里只剩空行、序列化时本就归一，插入前先齐平。
        const pasted = normalizePasteText(text).replace(/\n+$/, "");
        // PM 的 text 节点可带 \n（实测 schema.text/create 与 nodeFromJSON 的 getJSON 都保住换行，
        // TipTap 代码块自带的 VSCode 粘贴插件也是 schema.text 整段建节点），故整段原文一个 text 子节点即可。
        const node = codeBlockType.create(null, pasted ? view.state.schema.text(pasted) : null);
        const tr = view.state.tr.replaceSelectionWith(node);
        // 落点可能停在代码块内、或把紧随其后的叶子节点（图片）选成 NodeSelection：
        // 后者不补段落，下一次打字会直接替换掉那张图，故两种都要收口。
        const sel = tr.selection;
        const inCodeBlock = sel.$from.parent.type.name === "codeBlock";
        const nodeSel = sel instanceof NodeSelection ? sel : null;
        const codeNodeSelected = nodeSel?.node.type.name === "codeBlock";
        if (inCodeBlock || nodeSel) {
          const after = codeNodeSelected && nodeSel ? nodeSel.to : nodeSel ? nodeSel.from : sel.$from.after();
          const nodeAfter = tr.doc.nodeAt(after);
          if (nodeAfter?.isTextblock) {
            tr.setSelection(TextSelection.create(tr.doc, after + 1));
          } else if (paragraphType) {
            tr.insert(after, paragraphType.create());
            tr.setSelection(TextSelection.create(tr.doc, after + 1));
          }
        }
        view.dispatch(tr);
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

  // 外部文本的已挂载插入口（选区引用 / 终端插入在 Thread 视图时）：只做尾部追加事务，
  // onUpdate 会自己持久化草稿，故这里不写 store（两路互斥防重，见 tailInsert.ts 文件头）。
  // 整档 setContent/swapDoc 会清 undo 历史并把光标打回开头，所以只插入 appendTextNodes
  // 新增的尾巴节点；无实质内容时 store 侧 load 本就按空档回 undefined（save 删空档），
  // 故 prev 按 undefined 算、整段替换那几只空块，落盘形态与 appendText 逐字一致。
  // 退订在清理里：卸载/换 thread 后不再把文本插进别的 thread 的编辑器（threadRef 守卫同理）。
  useEffect(() => {
    if (!editor || editor.isDestroyed) return;
    const tid = threadId;
    return registerTailInsert(tid, (text) => {
      const ed = editorRef.current;
      if (!ed || ed.isDestroyed || text === "" || threadRef.current !== tid) return false;
      try {
        const cur = ed.getJSON() as unknown as Doc;
        const curContent = Array.isArray(cur.content) ? cur.content : [];
        const substantive = hasBlocks(cur);
        const next = appendTextNodes(substantive ? cur : undefined, text);
        const added = substantive ? (next.content ?? []).slice(curContent.length) : (next.content ?? []);
        if (added.length === 0) return false;
        const nodes = added.map((n) => ed.schema.nodeFromJSON(n));
        const tr = ed.view.state.tr;
        if (substantive) tr.insert(ed.view.state.doc.content.size, nodes);
        else tr.replaceWith(0, ed.view.state.doc.content.size, nodes);
        tr.scrollIntoView();
        ed.view.dispatch(tr);
      } catch (e) {
        log.warn("input.external_insert_failed", "外部文本插入编辑器失败，回落草稿存储 thread=" + tid, e);
        return false;
      }
      // 已 dispatch 的插入不回滚：focus 失败只留日志，绝不能让调用方回落 store 再追加一份。
      try {
        ed.commands.focus("end");
      } catch (e) {
        log.warn("input.external_insert_focus_failed", "外部文本插入后聚焦失败（文本已入编辑器）thread=" + tid, e);
      }
      return true;
    });
  }, [editor, threadId]);

  // 移动端新建后聚焦：编辑器就绪即把光标放到末尾，聚焦完回调消费防重抢。
  useEffect(() => {
    if (!autoFocus || !editor || editor.isDestroyed) return;
    editor.commands.focus("end");
    onAutoFocused?.();
  }, [autoFocus, editor, onAutoFocused]);

  // 把行内 ghost 数据写进插件：数据源是建议插件的 {query, items} 快照首项，只发 meta 不改文档。
  // compact 模式 query 含 "/compact " 头，已输入段长取 item.arg 而非 query 长，免得后缀算偏。
  useLayoutEffect(() => {
    if (!editor || editor.isDestroyed) return;
    // 快照带 tid：同实例切 Thread 时旧建议的首项绝不喂给新 Thread 的 ghost（串台守卫）。
    const first = slashSnap.active && slashSnap.tid === threadId ? slashSnap.items[0] : undefined;
    const suffix = first
      ? first.mode === "compact"
        ? first.name.slice(first.arg.length)
        : first.name.slice(slashSnap.query.length)
      : "";
    const desc = first?.description ?? "";
    const sig = `${threadId}\u0000${suffix}\u0000${desc}`;
    if (ghostSigRef.current === sig) return;
    ghostSigRef.current = sig;
    editor.view.dispatch(editor.state.tr.setMeta(slashGhostKey, { suffix, desc }));
  }, [editor, threadId, slashSnap]);

  // 删除块的 GC：Backspace/× 使节点离文档后释放其 objectURL 与 File（发送飞行期 clearContent 例外，见下方飞行守卫）。
  // 每次文档变化顺手 1s 节流刷一次后端（切 Thread/卸载/pagehide 时再立即刷一次）。
  useEffect(() => {
    if (!editor) return;
    const onUpdate = () => {
      // 手动编辑即退出召回；装回历史时 recalling 为 true，本行不触发清零。
      if (!recallingRef.current) recallIdxRef.current = -1;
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
        const has = hasBlocks(cur);
        if (has) sentSuppressRef.current = null;
        // 桌面端不渲染发送钮，别为没人读的状态引发一次多余重渲染。
        if (NO_HOVER_DEVICE) setHasContent(has);
      } catch (e) {
        log.warn("input.suppress_check_failed", "发送抑制判断取档失败，已跳过本次判断", e);
        // 取档失败跳过 suppress 判断
      }
      try {
        // 复用上方已取 cur，不再二次 getJSON；cur 为空即上方取档失败，本次节流跳过。
        if (cur) scheduleBackendDraft(cur);
      } catch (e) {
        log.warn("input.draft_schedule_failed", "草稿节流取档失败，跳过本次节流 thread=" + threadRef.current, e);
        // 取档失败跳过本次节流
      }
      // 字数/token 统计：跟着这次文档更新现算，不另挂监听、不碰 getJSON（纯文本直读文档）。
      try {
        applyStats(docPlainText(editor));
      } catch (e) {
        log.warn("input.text_stats_failed", "尾输入字数统计失败，跳过本次刷新", e);
      }
    };
    onUpdate();
    editor.on("update", onUpdate);
    return () => {
      editor.off("update", onUpdate);
    };
  }, [editor, scheduleBackendDraft, applyStats]);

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
        syncDocState(backend);
      }
      return;
    }
    // 切 Thread 存档走卸载 flush（下方 pagehide/卸载 effect）：App 按 threadId 整块重挂，
    // 旧 TailInput 先卸载刷盘，这里不再同实例换 Thread 分支存档（死分支）。
    last.current = { thread: threadId, editor };
    const mem = tailDrafts.load(threadId);
    if (mem) {
      const sanitized = sanitizeDocMarks(mem);
      swapDoc(editor, sanitized);
      syncDocState(sanitized);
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
      syncDocState(backend);
    }
  }, [threadId, editor, initialDraft, persistNow, syncDocState]);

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

  return (
    <TailImageCtx.Provider value={retryValue}>
      <div className="tail-input" onClick={handleWrapClick}>
        <div className="tail-editor-slot">
          <EditorContent editor={editor} />
        </div>
        {NO_HOVER_DEVICE && (
          <div className="tail-send-row">
            {/* mousedown 先 preventDefault：点钮不让编辑器失焦丢选区；submit 本身会清稿并重新聚焦。 */}
            <button
              type="button"
              className="tail-send-btn"
              disabled={!hasContent}
              title={running ? "取消当前运行并改发这条" : "发送"}
              aria-label={running ? "转向：取消当前运行并改发这条" : "发送"}
              onMouseDown={(e) => e.preventDefault()}
              onClick={(e) => {
                e.stopPropagation();
                submitRef.current();
              }}
            >
              <Icon name="arrow-up" size={16} strokeWidth={2} />
              {running ? "转向" : "发送"}
            </button>
          </div>
        )}
        {/* 字数/token 统计行：没有可见字符时整行不渲染（不留空占位）。
            排在发送钮之后而不是编辑器与钮之间——首字才冒出来的这一行若排在钮前面，触屏下会把发送钮顶下去一截。
            aria-hidden：它只是视觉辅助，逐键变化的朗读会盖住输入本身；读屏用户本就在编辑自己的文本，不缺这条信息。 */}
        {statsLabel !== "" && (
          <div className={statsWarn ? "tail-stats is-over" : "tail-stats"} aria-hidden="true">
            {statsLabel}
          </div>
        )}
      </div>
    </TailImageCtx.Provider>
  );
}
