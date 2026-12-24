import type { Content, EditorOptions } from "@tiptap/core";
import type { Node as PMNode } from "@tiptap/pm/model";
import { NodeSelection, Selection, TextSelection } from "@tiptap/pm/state";
import { normalizePasteText, shouldFencePaste } from "./pasteFence";
import { inputHistory, textToDoc } from "./inputHistory";
import { moveSelectedImage } from "./imageMove";
import { slashSuggestionKey } from "./SlashMenu";
import { fileSuggestionKey } from "./FileMenu";
import { collectImageFiles, type TailEditor } from "./tailInputParts";
import { editorComboboxAttrs } from "./tailEditorA11y";
import type { Doc } from "./tailDrafts";

// 反缩进按 tab-size: 4 同宽剥空格前缀（行首是 \t 时整颗剥掉，见 handleKeyDown）。
const OUTDENT_SPACES = /^ {1,4}/;

// 尾部输入块的编辑器回调组（DOM attributes / 键盘 / 粘贴 / 拖拽）：与宿主组件同属尾输入块，
// 独立成文件只为让 TailInput.tsx 守住单文件行数红线（宿主还背着草稿节流/发送/斜杠面板状态）。
// 传 getter 而非 ref 对象：读值都发生在编辑器回调里（commit 之后），构造期不碰 ref。
export function createTailEditorProps(deps: {
  // aria-describedby 指的视觉隐藏说明节点 id（由 TailInput 的 useId 生成，跟着组件实例走）。
  helpId: string;
  onSubmit: () => void;
  isSending: () => boolean;
  getEditor: () => TailEditor | null;
  setRecalling: (value: boolean) => void;
  getRecallIdx: () => number;
  setRecallIdx: (value: number) => void;
  getThreadId: () => string;
  addFiles: (files: File[]) => void;
}): EditorOptions["editorProps"] {
  return {
    // combobox 静态语义（role/aria-autocomplete/aria-haspopup/aria-describedby + expanded 默认值）；
    // 动态三属性由菜单写 DOM，见 tailEditorA11y。
    // 函数形式：每次 props 刷新按当前 locale 重算（aria-label 会随编辑器更新重写）。
    attributes: () => editorComboboxAttrs(deps.helpId),
    handleKeyDown: (view, event) => {
      // 组词期一律交还输入法：keyCode 229 是 IME 占用键盘的通用标记（Safari/Android 必备），
      // 只判 isComposing 会漏掉部分浏览器的乱序事件（如 Safari 先 compositionend 后 keydown）。
      if (event.isComposing || event.keyCode === 229) return false;
      if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
        event.preventDefault();
        deps.onSubmit();
        return true;
      }
      // 历史召回排在 IME 守卫之后，且任一建议菜单（/ 命令、@ 文件）打开时直接放行给插件
      // （↑↓/Esc 归菜单导航，否则第一个菜单开着时按 ↑↓ 会被历史召回抢走）；
      // 这里只处理无修饰键、非发送中的 ↑↓/Esc，组词期已由首行守卫交还输入法。
      if (slashSuggestionKey.getState(view.state)?.active) return false;
      if (fileSuggestionKey.getState(view.state)?.active) return false;
      // Tab / Shift+Tab 缩进：菜单开着时上面已放行（Tab 归菜单选中项）。只认裸 Tab 与裸
      // Shift+Tab（带 ⌥/⌘/Ctrl 的组合不劫持，仍交浏览器）。缩进：选区跨逻辑行时给每行行首插
      // \t 整体缩进，否则在光标处插 \t（有选区则连选中内容一并替换，与打字一致）；
      // 反缩进：每行行首剥掉一个 \t 或至多 4 个空格（与 tab-size: 4 同宽），没得剥也吃键（不跳焦点）。
      if (event.key === "Tab" && !event.altKey && !event.metaKey && !event.ctrlKey) {
        const { state } = view;
        const sel = state.selection;
        // 图片块 NodeSelection / 块间 GapCursor 没有可缩进的逻辑行，交还浏览器默认。
        if (!(sel instanceof TextSelection)) return false;
        const { from, to } = sel;
        if (!event.shiftKey) {
          // 跨行判据取选区文本里的换行：blockSeparator/leafText 都填 "\n"，跨段落、hardBreak、
          // 代码块内 \n 都算；末位恰停在下一行行首时 textBetween 不含它，与「该行未触达」同口径。
          const multiLine = from !== to && state.doc.textBetween(from, to, "\n", "\n").includes("\n");
          if (multiLine) {
            const lines = touchedLines(state.doc, from, to);
            if (lines.length === 0) return false;
            const tab = state.schema.text("\t");
            const tr = state.tr;
            // 倒序插：先插后面的行首，前面几行的位置才不被已插的 \t 推移。
            for (let i = lines.length - 1; i >= 0; i--) tr.insert(lines[i]!.start, tab);
            event.preventDefault();
            view.dispatch(tr);
            return true;
          }
          event.preventDefault();
          view.dispatch(state.tr.insertText("\t"));
          return true;
        }
        const tr = state.tr;
        const lines = touchedLines(state.doc, from, to);
        for (let i = lines.length - 1; i >= 0; i--) {
          const line = lines[i]!;
          const head = state.doc.textBetween(line.start, line.end, "", "");
          if (head.startsWith("\t")) tr.delete(line.start, line.start + 1);
          else {
            const spaces = OUTDENT_SPACES.exec(head)?.[0].length ?? 0;
            if (spaces > 0) tr.delete(line.start, line.start + spaces);
          }
        }
        event.preventDefault();
        if (tr.docChanged) view.dispatch(tr);
        return true;
      }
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
      if (!event.shiftKey && !event.altKey && !event.metaKey && !event.ctrlKey && !deps.isSending()) {
        const loadRecall = (doc: Doc): boolean => {
          const ed = deps.getEditor();
          if (!ed || ed.isDestroyed) return false;
          // recalling 挡住 setContent 引发的 onUpdate 清零：装回本身不算手动编辑。
          deps.setRecalling(true);
          ed.commands.setContent(doc as unknown as Content);
          ed.commands.focus("end");
          deps.setRecalling(false);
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
          const list = inputHistory.list(deps.getThreadId());
          const next = deps.getRecallIdx() + 1;
          // 越界放行默认行为（光标正常上移），已到最旧一条时不再吞键。
          if (next >= list.length) return false;
          const text = list[list.length - 1 - next];
          if (text === undefined) return false;
          // 索引等装回成功后再写：装回失败不消耗位置。
          if (!loadRecall(textToDoc(text))) return false;
          deps.setRecallIdx(next);
          event.preventDefault();
          return true;
        }
        if (event.key === "ArrowDown") {
          if (!view.state.selection.empty || !onLastLine || deps.getRecallIdx() < 0 || hasImage()) return false;
          const list = inputHistory.list(deps.getThreadId());
          const next = deps.getRecallIdx() - 1;
          const text = next < 0 ? null : list[list.length - 1 - next];
          if (next >= 0 && text === undefined) return false;
          if (!loadRecall(text === null ? { type: "doc", content: [{ type: "paragraph" }] } : textToDoc(text))) return false;
          deps.setRecallIdx(next);
          event.preventDefault();
          return true;
        }
        if (event.key === "Escape") {
          if (deps.getRecallIdx() < 0) return false;
          deps.setRecallIdx(-1);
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
        if (deps.isSending()) return true;
        event.preventDefault();
        deps.addFiles(imgs);
        return true;
      }
      const text = cd.getData("text/plain");
      if (!text || !shouldFencePaste(text)) return false;
      // sending 期大段文本同样吞掉不落块（与图片口径一致）；短文本已在上一行放行默认插入，不在此误吞。
      if (deps.isSending()) return true;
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
      if (deps.isSending()) return true;
      event.preventDefault();
      const hit = view.posAtCoords({ left: event.clientX, top: event.clientY });
      if (hit) view.dispatch(view.state.tr.setSelection(Selection.near(view.state.doc.resolve(hit.pos))));
      deps.addFiles(files);
      return true;
    },
  };
}

// 逻辑行与历史召回同口径：段落内 hardBreak、代码块内 \n 都算换行。
// 返回选区触达的逻辑行（升序）；行范围 [start, end) 只含行内正文位置（换行符 / hardBreak 不算，
// 即 end = 下一行行首 - 1）。折叠光标取光标所在的那一行；非折叠选区取触达的行（
// 末位恰停在下一行行首时不算触达该行，换行位置归上一行）。
function touchedLines(doc: PMNode, from: number, to: number): { start: number; end: number }[] {
  const lines: { start: number; end: number }[] = [];
  const collapsed = from === to;
  doc.forEach((node, pos) => {
    if (!node.isTextblock) return;
    const c = pos + 1;
    const contentEnd = c + node.content.size;
    // 整块在选区之外（后块起点即选区末位也算之外）：跳过，免得白算子节点。
    if (collapsed ? from < c || from > contentEnd : contentEnd < from || c >= to) return;
    const lineStarts = [c];
    let offset = 0;
    for (let i = 0; i < node.childCount; i++) {
      const child = node.child(i);
      if (child.isText) {
        const text = child.text ?? "";
        for (let k = text.indexOf("\n"); k !== -1; k = text.indexOf("\n", k + 1)) lineStarts.push(c + offset + k + 1);
      } else if (child.type.name === "hardBreak") {
        lineStarts.push(c + offset + child.nodeSize);
      }
      offset += child.nodeSize;
    }
    for (let i = 0; i < lineStarts.length; i++) {
      const start = lineStarts[i]!;
      const end = i + 1 < lineStarts.length ? lineStarts[i + 1]! - 1 : contentEnd;
      const hit = collapsed ? start <= from && from <= end : start < to && end >= from;
      if (hit) lines.push({ start, end });
    }
  });
  return lines;
}
