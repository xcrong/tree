// 流与尾输入编辑器域 Tailwind 常量（原 stream.module.css 541 行迁入，module 文件已删）。
// 键名与旧 CSS Module 驼峰键一致，调用点只换 import 来源（同 primitives 的 ui 口径）。
// 每个值首词是原 kebab 类名标记：只作 DOM 查询钩子（closest/引用锚点）与
// 上下文变体的锚点（[.md-body_&]、[&.is-open] 等），本身不带任何样式；
// 全部视觉声明都是其后的 Tailwind 工具类，取值经 @theme inline 映射到 --tree-*
// token（styles/tailwind.css），深浅模式自动跟随。markdown/推理/尾编辑器的
// 后代排版用 [&_p] 式后代变体写在容器常量里；第三方类（.tiptap/.ProseMirror/
// .katex-display）同样以后代变体指认，不给它们建常量。
// 个别工具类带 !：与 ui 原语/同元素另一常量同特异度时，Tailwind 生成顺序
// （按属性与类名排序）会翻掉原 CSS 的后写胜出，! 把原级联钉死。
// keyframes（block-pulse / motto-in / px-stem / px-b0..4）与 ::highlight
// 引用高亮在 styles/tailwind.css 末尾（::highlight 无法用工具类表达）。
export const stream = {
  empty: "empty text-dim text-sm leading-5 pt-1.5 pr-2 pb-1.5 pl-2",
  dot:
    "dot inline-flex items-center justify-center w-4 h-4 shrink-0 [.done-line_&]:w-[6px] " +
    "[.done-line_&]:h-[6px] [.done-line_&.status-succeeded]:bg-ok " +
    "[.done-line_&.status-failed]:bg-danger [.done-line_&.status-pending]:bg-pending " +
    "[.done-line_&.status-paused]:bg-paused [.done-line_&.status-suspended]:bg-suspended",
  scroll:
    "scroll flex-1 overflow-y-auto pt-0 pr-6 pb-5 pl-6 overscroll-contain " +
    "[&.streaming]:[overflow-anchor:none] " +
    "[&.scroll-super]:[background:radial-gradient(ellipse_75%_280px_at_50%_-80px,_var(--tree-status-ok-bg),_transparent_70%),_linear-gradient(180deg,_var(--tree-accent-soft-bg),_transparent_260px)] " +
    "max-[720px]:pt-4 max-[720px]:pr-3 max-[720px]:pb-[calc(16px_+_env(safe-area-inset-bottom,_0px))] " +
    "max-[720px]:pl-3",
  superBanner: "super-banner mb-[calc(var(--tree-space-2)_*_-1)]",
  stream:
    "stream flex flex-col gap-4 max-w-[860px] pt-6 [&:has(>.tail-input)]:min-h-full " +
    "[.stream-with-nav_&]:min-w-0",
  streamEmpty:
    "stream-empty flex flex-col gap-4 text-dim text-md pt-8 pr-6 pb-8 pl-6 max-w-[860px] [&_p]:mt-0 " +
    "[&_p]:mr-0 [&_p]:mb-0 [&_p]:ml-0",
  streamTitle:
    "stream-title text-xl font-bold tracking-[-0.015em] leading-[1.35] mt-0 mr-0 mb-0 ml-0 pb-3 " +
    "border-b-2 border-b-grass [.stream-title-row_&]:flex-1 [.stream-title-row_&]:min-w-0",
  streamTitleRow: "stream-title-row flex items-start gap-3",
  commentsEntry:
    "comments-entry shrink-0 mt-1 bg-accent-soft border border-accent-line rounded-full text-accent " +
    "text-xs leading-[1.5] pt-1 pr-3 pb-1 pl-3 cursor-pointer hover:border-accent",
  loadEarlier:
    "load-earlier self-center bg-transparent border border-line rounded-full text-dim text-xs " +
    "leading-[1.5] pt-1 pr-3 pb-1 pl-3 cursor-pointer enabled:hover:border-accent " +
    "enabled:hover:text-accent disabled:opacity-45 disabled:cursor-not-allowed",
  parentThreadBack:
    "parent-thread-back self-start inline-flex items-center gap-1 max-w-full bg-transparent border " +
    "border-line rounded-md text-accent text-sm leading-[1.5] pt-1 pr-3 pb-1 pl-3 cursor-pointer " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-accent-soft hover:border-accent " +
    "max-[720px]:[@media(hover:none)]:min-h-10",
  parentThreadBackBottom: "parent-thread-back-bottom mt-3",
  parentThreadBackTop: "parent-thread-back-top mb-2",
  subSummary: "sub-summary text-xs text-dim leading-[1.5]",
  parentThreadBackText: "parent-thread-back-text min-w-0 whitespace-nowrap overflow-hidden text-ellipsis",
  // scroll-mt-3（12px）与 utils/msgNav 的 NAV_JUMP_TOP_MARGIN 同值：目录跳转已按阅读线落点、不吃它，
  // 但 quoteAnchor 的 scrollIntoView 仍吃；改任一处记得对齐另一处。
  seg:
    "seg flex flex-col gap-2 pt-3.5 -mt-3.5 [content-visibility:auto] " +
    "[contain-intrinsic-size:auto_240px] [.seg+&]:mt-[calc(var(--tree-space-2)_-_14px)] " +
    "[&[id]]:scroll-mt-3",
  userTurn:
    "user-turn flex flex-col gap-2 bg-user border border-user-line border-l-3 border-l-accent " +
    "rounded-lg shadow-sm pt-3 pr-4 pb-3 pl-4 [&.is-pending]:relative",
  pendingSteerBadge: "pending-steer-badge absolute top-2 right-3",
  userPara:
    "user-para mt-0 mr-0 mb-0 ml-0 text-ink text-md font-medium leading-[1.7] whitespace-pre-wrap " +
    "break-words [&_a]:text-accent [&_code]:font-mono [&_code]:text-xs [&_code]:bg-code-inline " +
    "[&_code]:rounded-sm [&_code]:pt-[1px] [&_code]:pr-[5px] [&_code]:pb-[1px] [&_code]:pl-[5px]",
  segTime: "seg-time text-faint text-2xs font-mono leading-[1.4]",
  userTextWrap: "user-text-wrap relative flex flex-col",
  userText:
    "user-text flex flex-col gap-2 max-h-[var(--tree-user-clamp)] overflow-hidden " +
    "[-webkit-mask-image:linear-gradient(to_bottom,_rgb(0,0,0)_70px,_transparent_var(--tree-user-clamp))] " +
    "[mask-image:linear-gradient(to_bottom,_rgb(0,0,0)_70px,_transparent_var(--tree-user-clamp))] " +
    "[&.is-open]:max-h-none [&.is-open]:overflow-visible [&.is-open]:[-webkit-mask-image:none] " +
    "[&.is-open]:[mask-image:none]",
  userTurnToggle:
    "user-turn-toggle self-end [&.is-float]:absolute [&.is-float]:right-0 [&.is-float]:bottom-0 " +
    "[&.is-float]:bg-user [&.is-float]:border-user-line [&.is-float:hover]:bg-accent-soft " +
    "[&.is-float:hover]:border-accent shrink-0 bg-transparent border border-line rounded-sm " +
    "text-accent text-xs leading-[1.4] pt-0.5 pr-2 pb-0.5 pl-2 cursor-pointer " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-accent-soft hover:border-accent " +
    "max-[720px]:[@media(hover:none)]:inline-flex max-[720px]:[@media(hover:none)]:items-center " +
    "max-[720px]:[@media(hover:none)]:justify-center max-[720px]:[@media(hover:none)]:min-h-10",
  userCode:
    "user-code mt-0 mr-0 mb-0 ml-0 bg-code-block border border-line rounded-md pt-2 pr-3 pb-2 pl-3 " +
    "font-mono text-xs leading-[1.6] overflow-x-auto whitespace-pre-wrap break-words " +
    "[.user-turn_&]:bg-panel",
  userQuoteCard:
    "user-quote-card flex flex-col gap-1 pt-2 pr-3 pb-2 pl-3 bg-panel border border-user-line " +
    "border-l-3 border-l-accent rounded-md",
  userQuoteLabel:
    "user-quote-label flex items-baseline gap-1.5 min-w-0 w-full pt-0 pr-0 pb-0 pl-0 border-none " +
    "bg-transparent text-inherit font-[inherit] text-[length:inherit] [font-weight:inherit] " +
    "leading-[inherit] text-left cursor-pointer max-[720px]:[@media(hover:none)]:inline-flex " +
    "max-[720px]:[@media(hover:none)]:items-center max-[720px]:[@media(hover:none)]:justify-center " +
    "max-[720px]:[@media(hover:none)]:min-h-10",
  userQuoteTag:
    "user-quote-tag shrink-0 text-2xs text-dim transition-[color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] [.user-quote-label:hover_&]:text-accent",
  userQuoteSnippet:
    "user-quote-snippet flex-1 min-w-0 text-sm text-ink-2 whitespace-nowrap overflow-hidden " +
    "text-ellipsis transition-[color] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "[.user-quote-label:hover_&]:text-ink",
  userQuoteSrc: "user-quote-src text-sm leading-[1.6] text-ink-2 whitespace-pre-wrap break-words",
  userQuoteComment: "user-quote-comment text-md font-medium leading-[1.7] text-ink whitespace-pre-wrap break-words",
  userImages: "user-images flex gap-2 flex-wrap mt-0 mr-0 mb-0 ml-0",
  userThumb: "user-thumb w-30 h-30 object-cover rounded-md border border-line",
  zoomableImgBtn:
    "zoomable-img-btn inline-flex pt-0 pr-0 pb-0 pl-0 border-none bg-transparent cursor-zoom-in " +
    "rounded-md leading-none [&_img]:block [.md-body_&]:max-w-full [.md-body_&_img]:max-w-full " +
    "[.md-body_&_img]:h-auto",
  imgLightboxMask:
    "img-lightbox-mask fixed inset-0 z-75 bg-mask flex items-center justify-center pt-6 pr-6 pb-6 " +
    "pl-6 cursor-zoom-out max-[720px]:pt-2 max-[720px]:pr-2 max-[720px]:pb-2 max-[720px]:pl-2",
  imgLightboxPanel: "img-lightbox-panel contents",
  imgLightboxImg: "img-lightbox-img max-w-full max-h-full object-contain rounded-md shadow-lg",
  imgLightboxClose:
    "img-lightbox-close absolute top-3 right-3 w-9 h-9 rounded-full border border-line bg-panel " +
    "text-ink text-lg cursor-pointer leading-none pt-0 pr-0 pb-0 pl-0 hover:border-accent " +
    "hover:text-accent",
  tailImageBlock:
    "tail-image-block relative block mt-1.5 mr-0 mb-1.5 ml-0 max-w-[240px] border border-line " +
    "rounded-md overflow-hidden [&_img]:block [&_img]:w-full [&_img]:h-auto " +
    "[&.ProseMirror-selectednode]:outline-2 [&.ProseMirror-selectednode]:outline-accent " +
    "[&.ProseMirror-selectednode]:outline-offset-1",
  tailImageBlockError: "tail-image-block-error border-danger!",
  tailImageErrorNote:
    "tail-image-error-note absolute top-0 left-0 right-0 pt-0.5 pr-1.5 pb-0.5 pl-1.5 bg-danger-bg " +
    "text-danger text-2xs leading-[1.5] whitespace-nowrap overflow-hidden text-ellipsis",
  tailQuoteBlock:
    "tail-quote-block flex flex-col gap-1 mt-1.5 mr-0 mb-1.5 ml-0 pt-2 pr-3 pb-2 pl-3 bg-panel border " +
    "border-line border-l-3 border-l-accent rounded-md [&.ProseMirror-selectednode]:outline-2 " +
    "[&.ProseMirror-selectednode]:outline-accent [&.ProseMirror-selectednode]:outline-offset-1",
  tailQuoteRow: "tail-quote-row flex items-center gap-2 min-w-0",
  tailQuoteLabel:
    "tail-quote-label flex-1 min-w-0 flex items-baseline gap-1.5 pt-0 pr-0 pb-0 pl-0 border-none " +
    "bg-transparent text-inherit font-[inherit] text-[length:inherit] [font-weight:inherit] " +
    "leading-[inherit] text-left cursor-pointer max-[720px]:[@media(hover:none)]:inline-flex " +
    "max-[720px]:[@media(hover:none)]:items-center max-[720px]:[@media(hover:none)]:justify-center " +
    "max-[720px]:[@media(hover:none)]:min-h-10",
  tailQuoteTag:
    "tail-quote-tag shrink-0 text-2xs text-dim transition-[color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] [.tail-quote-label:hover_&]:text-accent",
  tailQuoteSnippet:
    "tail-quote-snippet flex-1 min-w-0 text-sm text-ink-2 whitespace-nowrap overflow-hidden " +
    "text-ellipsis transition-[color] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "[.tail-quote-label:hover_&]:text-ink",
  tailQuoteRemove:
    "tail-quote-remove inline-flex items-center justify-center w-6 h-6 pt-0 pr-0 pb-0 pl-0 " +
    "bg-transparent border border-line rounded-sm text-ink-2 cursor-pointer " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-accent-soft hover:border-accent hover:text-accent",
  tailQuoteSrc: "tail-quote-src text-sm leading-[1.6] text-ink-2 whitespace-pre-wrap break-words",
  tailQuoteComment: "tail-quote-comment text-md leading-[1.7] text-ink whitespace-pre-wrap break-words",
  tailImageMask:
    "tail-image-mask absolute top-auto right-0 bottom-0 left-0 text-2xs text-center pt-0.5 pr-0 " +
    "pb-0.5 pl-0 bg-mask text-panel",
  tailImageActions:
    "tail-image-actions absolute top-auto right-0 bottom-0 left-0 flex gap-1 justify-center pt-1 pr-1 " +
    "pb-1 pl-1 bg-mask",
  tailImageRemove:
    "tail-image-remove absolute top-[2px] right-[2px] w-5 h-5 rounded-full border border-line " +
    "bg-panel cursor-pointer text-xs leading-none pt-0 pr-0 pb-0 pl-0 " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] after:content-[''] after:absolute after:top-[-3px] after:right-[-3px] " +
    "after:bottom-[-11px] after:left-[-11px] hover:bg-accent-soft hover:border-accent " +
    "hover:text-accent",
  tailImageZoom: "tail-image-zoom right-[34px] cursor-zoom-in",
  mdBody:
    "md-body text-md leading-[1.7] break-words [&>*:first-child]:mt-0 [&>*:last-child]:mb-0 " +
    "[&_p]:mt-2 [&_p]:mr-0 [&_p]:mb-2 [&_p]:ml-0 [&_h1]:mt-6 [&_h1]:mr-0 [&_h1]:mb-2 [&_h1]:ml-0 " +
    "[&_h1]:leading-[1.35] [&_h1]:tracking-[-0.01em] [&_h2]:mt-6 [&_h2]:mr-0 [&_h2]:mb-2 [&_h2]:ml-0 " +
    "[&_h2]:leading-[1.35] [&_h2]:tracking-[-0.01em] [&_h3]:mt-6 [&_h3]:mr-0 [&_h3]:mb-2 [&_h3]:ml-0 " +
    "[&_h3]:leading-[1.35] [&_h3]:tracking-[-0.01em] [&_h4]:mt-6 [&_h4]:mr-0 [&_h4]:mb-2 [&_h4]:ml-0 " +
    "[&_h4]:leading-[1.35] [&_h4]:tracking-[-0.01em] [&_h1]:text-xl [&_h1]:font-semibold " +
    "[&_h2]:text-lg [&_h2]:font-semibold [&_h3]:text-md [&_h3]:font-semibold [&_h4]:text-sm " +
    "[&_h4]:font-semibold [&_ul]:mt-2 [&_ul]:mr-0 [&_ul]:mb-2 [&_ul]:ml-0 [&_ul]:pl-6 [&_ol]:mt-2 " +
    "[&_ol]:mr-0 [&_ol]:mb-2 [&_ol]:ml-0 [&_ol]:pl-6 [&_blockquote]:mt-3 [&_blockquote]:mr-0 " +
    "[&_blockquote]:mb-3 [&_blockquote]:ml-0 [&_blockquote]:pt-0.5 [&_blockquote]:pr-0 " +
    "[&_blockquote]:pb-0.5 [&_blockquote]:pl-3 [&_blockquote]:border-l-3 " +
    "[&_blockquote]:border-l-faint [&_blockquote]:text-ink-2 [&_pre]:bg-code-block [&_pre]:border " +
    "[&_pre]:border-line [&_pre]:rounded-md [&_pre]:pt-2 [&_pre]:pr-3 [&_pre]:pb-2 [&_pre]:pl-3 " +
    "[&_pre]:overflow-x-auto [&_pre]:overscroll-contain [&_pre]:text-xs [&_code]:font-mono " +
    "[&_code]:text-xs [&_code]:bg-code-inline [&_code]:rounded-sm [&_code]:pt-[1px] [&_code]:pr-[5px] " +
    "[&_code]:pb-[1px] [&_code]:pl-[5px] [&_pre_code]:bg-transparent [&_pre_code]:pt-0 " +
    "[&_pre_code]:pr-0 [&_pre_code]:pb-0 [&_pre_code]:pl-0 [&_table]:block [&_table]:max-w-full " +
    "[&_table]:overflow-x-auto [&_table]:[border-collapse:collapse] [&_table]:mt-2 [&_table]:mr-0 " +
    "[&_table]:mb-2 [&_table]:ml-0 [&_table]:text-xs [&_th]:border [&_th]:border-line [&_th]:pt-1 " +
    "[&_th]:pr-2 [&_th]:pb-1 [&_th]:pl-2 [&_td]:border [&_td]:border-line [&_td]:pt-1 [&_td]:pr-2 " +
    "[&_td]:pb-1 [&_td]:pl-2 [&_a]:text-accent [&_.katex-display]:overflow-x-auto " +
    "[&_.katex-display]:overflow-y-hidden max-[720px]:[&_table]:block " +
    "max-[720px]:[&_table]:max-w-full max-[720px]:[&_table]:overflow-x-auto",
  codeBlockWrap:
    "code-block-wrap relative [&>pre]:my-[1em] [.md-body>&:first-child>pre]:mt-0 " +
    "[.md-body>&:last-child>pre]:mb-0 [.reasoning-body>&:first-child>pre]:mt-0 " +
    "[.reasoning-body>&:last-child>pre]:mb-0",
  codeCopyBtn:
    "code-copy-btn absolute top-[6px] right-[6px] z-1 border border-line bg-panel text-ink-2 text-2xs " +
    "leading-[1.4] rounded-sm pt-0.5 pr-2 pb-0.5 pl-2 cursor-pointer opacity-0 " +
    "transition-[opacity,color,border-color,background-color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] [.code-block-wrap:hover_&]:opacity-100 " +
    "[.code-block-wrap:focus-within_&]:opacity-100 focus-visible:opacity-100 enabled:hover:text-ink " +
    "enabled:hover:border-accent [&.is-ok]:text-ok [&.is-ok]:border-ok [&.is-ok]:bg-ok-bg " +
    "[&.is-ok:hover:not(:disabled)]:text-ok [&.is-ok:hover:not(:disabled)]:border-ok " +
    "[&.is-ok:hover:not(:disabled)]:bg-ok-bg disabled:cursor-default disabled:opacity-0 " +
    "[@media(hover:none)]:opacity-85 [@media(hover:none)]:min-h-8",
  mdBodyWrap: "md-body-wrap relative",
  reasoningBlock:
    "reasoning-block border border-line shadow-sm rounded-lg bg-panel pt-2 pr-3 pb-2 pl-3 " +
    "[.live-plain_&]:mt-0 [.live-plain_&]:mr-0 [.live-plain_&]:mb-2 [.live-plain_&]:ml-0",
  reasoningHead: "reasoning-head cursor-pointer text-xs text-dim",
  reasoningBody:
    "reasoning-body text-xs leading-[1.65] text-ink-2 break-words mt-2 mr-0 mb-0 ml-0 max-h-[320px] " +
    "overflow-y-auto [&>:first-child]:mt-0 [&>:last-child]:mb-0 [&_p]:mt-1 [&_p]:mr-0 [&_p]:mb-1 " +
    "[&_p]:ml-0 [&_h1]:mt-2 [&_h1]:mr-0 [&_h1]:mb-1 [&_h1]:ml-0 [&_h1]:text-[length:inherit] " +
    "[&_h1]:leading-[1.4] [&_h2]:mt-2 [&_h2]:mr-0 [&_h2]:mb-1 [&_h2]:ml-0 " +
    "[&_h2]:text-[length:inherit] [&_h2]:leading-[1.4] [&_h3]:mt-2 [&_h3]:mr-0 [&_h3]:mb-1 " +
    "[&_h3]:ml-0 [&_h3]:text-[length:inherit] [&_h3]:leading-[1.4] [&_h4]:mt-2 [&_h4]:mr-0 " +
    "[&_h4]:mb-1 [&_h4]:ml-0 [&_h4]:text-[length:inherit] [&_h4]:leading-[1.4] [&_ul]:mt-1 " +
    "[&_ul]:mr-0 [&_ul]:mb-1 [&_ul]:ml-0 [&_ul]:pl-5 [&_ol]:mt-1 [&_ol]:mr-0 [&_ol]:mb-1 [&_ol]:ml-0 " +
    "[&_ol]:pl-5 [&_li]:mt-0.5 [&_li]:mr-0 [&_li]:mb-0.5 [&_li]:ml-0 [&_blockquote]:mt-1 " +
    "[&_blockquote]:mr-0 [&_blockquote]:mb-1 [&_blockquote]:ml-0 [&_blockquote]:pt-0.5 " +
    "[&_blockquote]:pr-0 [&_blockquote]:pb-0.5 [&_blockquote]:pl-2 [&_blockquote]:border-l-3 " +
    "[&_blockquote]:border-l-faint [&_pre]:bg-code-block [&_pre]:border [&_pre]:border-line " +
    "[&_pre]:rounded-md [&_pre]:pt-2 [&_pre]:pr-3 [&_pre]:pb-2 [&_pre]:pl-3 [&_pre]:overflow-x-auto " +
    "[&_pre]:text-xs [&_code]:font-mono [&_code]:text-xs [&_code]:bg-code-inline [&_code]:rounded-sm " +
    "[&_code]:pt-[1px] [&_code]:pr-[5px] [&_code]:pb-[1px] [&_code]:pl-[5px] " +
    "[&_pre_code]:bg-transparent [&_pre_code]:pt-0 [&_pre_code]:pr-0 [&_pre_code]:pb-0 " +
    "[&_pre_code]:pl-0 [&_table]:block [&_table]:max-w-full [&_table]:overflow-x-auto " +
    "[&_table]:[border-collapse:collapse] [&_table]:mt-1 [&_table]:mr-0 [&_table]:mb-1 [&_table]:ml-0 " +
    "[&_table]:text-xs [&_th]:border [&_th]:border-line [&_th]:pt-0.5 [&_th]:pr-2 [&_th]:pb-0.5 " +
    "[&_th]:pl-2 [&_td]:border [&_td]:border-line [&_td]:pt-0.5 [&_td]:pr-2 [&_td]:pb-0.5 [&_td]:pl-2 " +
    "[&_a]:text-accent [&_.katex-display]:overflow-x-auto [&_.katex-display]:overflow-y-hidden",
  tailInput:
    "tail-input flex-1 min-h-24 mt-1 pb-[40vh] scroll-mb-[40vh] cursor-text " +
    "[&_.tiptap]:bg-transparent [&_.tiptap]:border-none [&_.tiptap]:pt-1 [&_.tiptap]:pr-0 " +
    "[&_.tiptap]:pb-1 [&_.tiptap]:pl-0 [&_.tiptap]:text-md [&_.tiptap]:leading-[1.7] " +
    "[&_.tiptap]:outline-none [&_.tiptap_p]:mt-1 [&_.tiptap_p]:mr-0 [&_.tiptap_p]:mb-1 " +
    "[&_.tiptap_p]:ml-0 [&_.ProseMirror:focus]:outline-none relative " +
    "max-[720px]:pb-[calc(40vh_+_env(safe-area-inset-bottom,_0px))] " +
    "max-[720px]:scroll-mb-[calc(40vh_+_env(safe-area-inset-bottom,_0px))] " +
    "max-[720px]:[&_.tiptap]:text-[16px]",
  tailEditor:
    "tail-editor [.tail-input_&]:bg-transparent [.tail-input_&]:border-none [.tail-input_&]:pt-1 " +
    "[.tail-input_&]:pr-0 [.tail-input_&]:pb-1 [.tail-input_&]:pl-0 [.tail-input_&]:text-md " +
    "[.tail-input_&]:leading-[1.7] [.tail-input_&]:outline-none [.tail-input_&]:[tab-size:4] " +
    "[.tail-input_&_p]:mt-1 [.tail-input_&_p]:mr-0 [.tail-input_&_p]:mb-1 [.tail-input_&_p]:ml-0 " +
    "[.tail-input_&_strong]:font-semibold [.tail-input_&_em]:italic [.tail-input_&_s]:line-through " +
    "[.tail-input_&_code]:font-mono [.tail-input_&_code]:text-xs [.tail-input_&_code]:bg-code-inline " +
    "[.tail-input_&_code]:rounded-sm [.tail-input_&_code]:pt-[1px] [.tail-input_&_code]:pr-[5px] " +
    "[.tail-input_&_code]:pb-[1px] [.tail-input_&_code]:pl-[5px] [.tail-input_&_pre]:mt-1 " +
    "[.tail-input_&_pre]:mr-0 [.tail-input_&_pre]:mb-1 [.tail-input_&_pre]:ml-0 " +
    "[.tail-input_&_pre]:pt-2 [.tail-input_&_pre]:pr-3 [.tail-input_&_pre]:pb-2 " +
    "[.tail-input_&_pre]:pl-3 [.tail-input_&_pre]:max-h-[240px] [.tail-input_&_pre]:overflow-auto " +
    "[.tail-input_&_pre]:overscroll-contain [.tail-input_&_pre]:bg-code-block " +
    "[.tail-input_&_pre]:border [.tail-input_&_pre]:border-line [.tail-input_&_pre]:rounded-md " +
    "[.tail-input_&_pre]:font-mono [.tail-input_&_pre]:text-xs [.tail-input_&_pre]:leading-[1.6] " +
    "[.tail-input_&_pre_code]:bg-transparent [.tail-input_&_pre_code]:pt-0 " +
    "[.tail-input_&_pre_code]:pr-0 [.tail-input_&_pre_code]:pb-0 [.tail-input_&_pre_code]:pl-0 " +
    "[.tail-input_&_pre_code]:rounded-none [.tail-input_&_pre_code]:text-[length:inherit] " +
    "[.tail-input_&_a]:text-accent [.tail-input_&_a]:underline [.tail-input_&_a]:cursor-pointer " +
    "[.tail-input_&_p.is-empty]:before:content-[attr(data-placeholder)] " +
    "[.tail-input_&_p.is-empty]:before:text-dim [.tail-input_&_p.is-empty]:before:pointer-events-none " +
    "[.tail-input_&_p.is-empty]:before:h-0 [.tail-input_&_p.is-empty]:before:float-left " +
    "max-[720px]:[.tail-input_&]:text-[16px]",
  tailSendRow: "tail-send-row flex justify-end mt-2 pb-[env(safe-area-inset-bottom,_0px)]",
  tailSendBtn:
    "tail-send-btn inline-flex items-center justify-center gap-1 min-h-11 min-w-22 pt-1.5 pr-3 pb-1.5 " +
    "pl-3 bg-accent text-panel border border-transparent rounded-md text-sm leading-[1.5] " +
    "cursor-pointer transition-[filter] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "enabled:hover:brightness-[0.93] enabled:active:brightness-[0.88] disabled:opacity-45 " +
    "disabled:cursor-default",
  tailResumeRow: "tail-resume-row flex justify-start mb-1",
  tailResumeBtn:
    "tail-resume-btn inline-flex items-center justify-center gap-1 pt-1 pr-2 pb-1 pl-2 bg-accent " +
    "text-panel border border-transparent rounded-md text-xs leading-[1.5] cursor-pointer " +
    "transition-[filter] duration-[var(--tree-duration)] ease-[var(--tree-ease)] " +
    "enabled:hover:brightness-[0.93] enabled:active:brightness-[0.88] disabled:opacity-45 " +
    "disabled:cursor-default",
  tailStats:
    "tail-stats mt-1 text-right text-xs leading-[1.5] text-dim pointer-events-none tabular-nums " +
    "[&.is-over]:text-warn-text",
  slashPopover: "slash-popover absolute z-20 min-w-[240px] max-w-[420px] pointer-events-none",
  selQuotePanel:
    "sel-quote-panel fixed z-20 flex flex-col gap-2 w-[min(340px,_calc(100vw_-_16px))] pt-3 pr-3 pb-3 " +
    "pl-3 bg-panel border border-line rounded-lg shadow-lg",
  selQuotePreview:
    "sel-quote-preview max-h-[4.8em] overflow-hidden pl-2 border-l-3 border-l-accent text-xs " +
    "leading-[1.6] text-ink-2 whitespace-pre-wrap break-words " +
    "[-webkit-mask-image:linear-gradient(to_bottom,_rgb(0,0,0)_55%,_transparent)] " +
    "[mask-image:linear-gradient(to_bottom,_rgb(0,0,0)_55%,_transparent)]",
  selQuoteInput:
    "sel-quote-input w-full min-h-14 max-h-[30vh] resize-none pt-2 pr-2 pb-2 pl-2 bg-code-block " +
    "border border-line rounded-md text-ink font-[inherit] text-sm leading-[1.6] placeholder:text-dim " +
    "focus:outline-none focus:border-accent focus:shadow-[var(--tree-focus-ring)] " +
    "max-[720px]:text-[16px]",
  selQuoteActions: "sel-quote-actions flex items-center gap-2",
  selQuoteHint: "sel-quote-hint flex-auto min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-xs text-dim",
  selQuoteBtn:
    "sel-quote-btn inline-flex items-center justify-center min-h-7 pt-[5px] pr-3 pb-[5px] pl-3 " +
    "bg-transparent border border-line rounded-md text-ink text-xs leading-[1.5] cursor-pointer " +
    "whitespace-nowrap touch-manipulation transition-[background-color,border-color,color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] enabled:hover:bg-accent-soft " +
    "enabled:hover:border-accent enabled:active:bg-accent-press enabled:active:border-accent " +
    "focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2 " +
    "disabled:opacity-45 disabled:cursor-default max-[720px]:[@media(hover:none)]:min-h-10",
  selQuoteBtnPrimary:
    "sel-quote-btn-primary bg-accent! border-transparent! text-panel! enabled:hover:bg-accent! " +
    "enabled:hover:border-transparent! enabled:hover:brightness-[0.93] enabled:active:bg-accent! " +
    "enabled:active:border-transparent! enabled:active:brightness-[0.88]",
  slashHoverTip:
    "slash-hover-tip absolute left-0 bottom-full mb-1 max-w-full bg-panel border border-line " +
    "rounded-md pt-1 pr-2 pb-1 pl-2 text-xs leading-[1.5] text-ink whitespace-normal break-words " +
    "pointer-events-none [.slash-popover[data-placement^='bottom']_&]:top-full " +
    "[.slash-popover[data-placement^='bottom']_&]:bottom-auto " +
    "[.slash-popover[data-placement^='bottom']_&]:mb-0 " +
    "[.slash-popover[data-placement^='bottom']_&]:mt-1",
  slashMenu:
    "slash-menu pointer-events-auto bg-panel border border-line rounded-lg shadow-lg pt-1 pr-1 pb-1 " +
    "pl-1 flex flex-col gap-0.5 max-h-[min(320px,_50vh)] overflow-y-auto",
  slashItem:
    "slash-item flex items-baseline gap-2 text-left bg-transparent border-none rounded-md pt-1.5 pr-2 " +
    "pb-1.5 pl-2 text-xs text-ink cursor-pointer transition-[background-color,color,box-shadow] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] [&_code]:font-mono [&_code]:text-xs " +
    "[&.is-active]:bg-accent-soft [&.is-active]:shadow-[inset_2px_0_0_var(--tree-accent)]",
  slashDesc:
    "slash-desc [.slash-item_&]:text-dim [.slash-item_&]:overflow-hidden " +
    "[.slash-item_&]:text-ellipsis [.slash-item_&]:whitespace-nowrap",
  tailEditorSlot: "tail-editor-slot relative",
  slashInlineGhost:
    "slash-inline-ghost inline text-dim text-sm leading-[inherit] pointer-events-none select-none " +
    "whitespace-nowrap",
  slashInlineGhostSuffix: "slash-inline-ghost-suffix font-mono",
  slashInlineGhostDesc: "slash-inline-ghost-desc font-sans ml-[1ch]",
  recapNote:
    "recap-note flex items-baseline gap-2 mt-2 pt-2 pr-3 pb-2 pl-3 bg-panel border border-line " +
    "rounded-md text-xs leading-[1.6] text-faint",
  recapNoteLabel: "recap-note-label shrink-0 font-semibold text-dim",
  recapNoteText: "recap-note-text whitespace-pre-wrap break-words",
  askCard: "ask-card mt-2",
  askCardLive: "ask-card-live border-l-3! border-l-waiting! shadow-md!",
  askHead: "ask-head flex items-baseline gap-2",
  askQuestion: "ask-question flex-1 min-w-0 text-md font-semibold leading-[1.6] whitespace-pre-wrap break-words",
  askOptions: "ask-options flex flex-col gap-2 mt-3",
  askOption:
    "ask-option flex flex-col items-start gap-0.5 w-full text-left pt-3 pr-4 pb-3 pl-4 bg-panel " +
    "border border-line rounded-lg cursor-pointer font-[inherit] text-[length:inherit] " +
    "[font-weight:inherit] leading-[inherit] text-inherit " +
    "transition-[background-color,border-color,transform] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] enabled:hover:bg-waiting-bg enabled:hover:border-waiting " +
    "enabled:hover:[transform:translateX(2px)] focus-visible:outline-2 focus-visible:outline-accent " +
    "focus-visible:outline-offset-2 disabled:cursor-default disabled:opacity-65",
  askOptionPicked: "ask-option-picked border-waiting bg-waiting-bg opacity-100",
  askOptionLabel: "ask-option-label text-sm font-semibold leading-[1.5]",
  askOptionDesc: "ask-option-desc text-xs leading-[1.5] text-dim",
  askAnswerText: "ask-answer-text mt-2 text-sm leading-[1.6] whitespace-pre-wrap break-words",
  askNote: "ask-note mt-2 text-xs leading-[1.6] text-dim whitespace-pre-wrap break-words",
  askFreeRow: "ask-free-row flex gap-2 mt-3",
  askFreeInput:
    "ask-free-input flex-1 min-w-0 pt-2 pr-3 pb-2 pl-3 bg-panel border border-line rounded-md " +
    "font-[inherit] text-sm [font-weight:inherit] leading-[inherit] text-inherit " +
    "focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-1 " +
    "max-[720px]:text-[16px]",
  askFreeSubmit:
    "ask-free-submit shrink-0 pt-0 pr-3 pb-0 pl-3 border border-accent-line! rounded-md! " +
    "bg-accent-soft! text-accent! text-sm font-semibold disabled:opacity-50 disabled:cursor-default " +
    "border-solid!",
  askError: "ask-error mt-2 text-xs leading-[1.6] text-danger whitespace-pre-wrap break-words",
  livePlain: "live-plain scroll-mb-[40vh] text-left",
  liveMd:
    "live-md [.live-plain_&]:text-md [.live-plain_&]:leading-[1.7] [.live-plain_&]:break-words " +
    "[.live-plain_&>*:first-child]:mt-0 [.live-plain_&>*:last-child]:mb-0 [.live-plain_&>ul+ul]:mt-0 " +
    "[.live-plain_&>ol+ol]:mt-0 [.live-plain_&>blockquote+blockquote]:mt-0",
  liveTicker:
    "live-ticker [.live-plain_&]:mt-0 [.live-plain_&]:mr-0 [.live-plain_&]:mb-1 [.live-plain_&]:ml-0 " +
    "[.live-plain_&]:overflow-hidden",
  liveTickerText:
    "live-ticker-text [.live-plain_&]:block [.live-plain_&]:whitespace-nowrap " +
    "[.live-plain_&]:overflow-hidden [.live-plain_&]:text-ellipsis [.live-plain_&]:text-xs " +
    "[.live-plain_&]:leading-[17px] [.live-plain_&]:font-mono [.live-plain_&]:text-faint",
  compactProgress:
    "compact-progress [.live-plain_&]:border [.live-plain_&]:border-accent-line " +
    "[.live-plain_&]:bg-accent-soft [.live-plain_&]:rounded-lg [.live-plain_&]:pt-2 " +
    "[.live-plain_&]:pr-3 [.live-plain_&]:pb-2 [.live-plain_&]:pl-3 [.live-plain_&]:mt-0 " +
    "[.live-plain_&]:mr-0 [.live-plain_&]:mb-2 [.live-plain_&]:ml-0",
  compactHead:
    "compact-head [.live-plain_&]:flex [.live-plain_&]:items-center [.live-plain_&]:gap-2 " +
    "[.live-plain_&]:text-xs [.live-plain_&]:text-dim [.live-plain_&]:mb-1",
  compactDot:
    "compact-dot [.live-plain_&]:w-[6px] [.live-plain_&]:h-[6px] [.live-plain_&]:rounded-full " +
    "[.live-plain_&]:bg-accent [.live-plain_&]:shrink-0",
  compactBody:
    "compact-body [.live-plain_&]:text-xs [.live-plain_&]:leading-[1.6] [.live-plain_&]:text-ink-2 " +
    "[.live-plain_&]:break-words [.live-plain_&]:max-h-[200px] [.live-plain_&]:overflow-y-auto " +
    "[.live-plain_&>*:first-child]:mt-0 [.live-plain_&>*:last-child]:mb-0",
  compactHistory:
    "compact-history border border-dashed border-line rounded-lg pt-2 pr-3 pb-2 pl-3 mt-0 mr-0 mb-3 " +
    "ml-0 bg-transparent",
  compactHistoryHead:
    "compact-history-head flex items-center gap-2 w-full border-0 bg-transparent pt-0 pr-0 pb-0 pl-0 " +
    "text-xs text-dim cursor-pointer text-left tabular-nums transition-[color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)]",
  compactHistoryDot: "compact-history-dot w-[6px] h-[6px] rounded-full bg-faint shrink-0",
  compactHistorySummary: "compact-history-summary flex-1 overflow-hidden text-ellipsis whitespace-nowrap",
  compactHistoryChev: "compact-history-chev shrink-0 text-faint",
  compactHistoryBody: "compact-history-body mt-2 text-xs leading-[1.6] text-ink-2 break-words",
  compactHistorySnapshot: "compact-history-snapshot text-dim",
  compactHistoryPath: "compact-history-path font-mono text-2xs break-all",
  pixelTree:
    "pixel-tree block [shape-rendering:crispEdges] [image-rendering:pixelated] " +
    "[.tree-cursor>&]:absolute [.tree-cursor>&]:left-0 [.tree-cursor>&]:bottom-[-6px] " +
    "[.tree-grove_.tree-cursor>&]:static",
  pixelBlock: "pixel-block block [shape-rendering:crispEdges] [image-rendering:pixelated]",
  pulse: "pulse [.pixel-block_&]:animate-[block-pulse_1.2s_ease-in-out_infinite]",
  treeCursor:
    "tree-cursor inline-block relative w-5 h-0 ml-2 [.tree-grove_&]:inline-flex " +
    "[.tree-grove_&]:static [.tree-grove_&]:w-auto [.tree-grove_&]:h-auto [.tree-grove_&]:ml-0 " +
    "[.tree-grove_&]:align-baseline [.tree-grove_&]:flex-none",
  treeGrove:
    "tree-grove flex items-end gap-1.5 flex-nowrap overflow-hidden relative after:content-[''] " +
    "after:absolute after:left-0 after:right-0 after:bottom-[-2px] after:h-[2px] after:bg-grass " +
    "[.switch-loading_&]:flex-1 [.switch-loading_&]:min-w-0",
  pxStem: "px-stem animate-[px-stem_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  pxB0: "px-b0 animate-[px-b0_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  pxB1: "px-b1 animate-[px-b1_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  pxB2: "px-b2 animate-[px-b2_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  pxB3: "px-b3 animate-[px-b3_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  pxB4: "px-b4 animate-[px-b4_var(--tree-grow)] [animation-delay:var(--tree-delay,_0s)]",
  groveWaiting: "grove-waiting flex flex-col gap-2 mt-2 [&>*]:min-w-0",
  groveMotto: "grove-motto mt-0 mr-0 mb-0 ml-0 flex min-w-0 text-xs leading-[17px] text-dim whitespace-nowrap",
  groveMottoText: "grove-motto-text min-w-0 overflow-hidden text-ellipsis animate-[motto-in_0.6s_var(--tree-ease)]",
  switchLoading: "switch-loading flex items-end gap-2 mt-2",
  switchLoadingText: "switch-loading-text shrink-0 text-xs text-dim pb-0.5",
  toolrun: "toolrun border border-line rounded-lg bg-panel shadow-sm overflow-hidden",
  toolrunHead:
    "toolrun-head flex gap-2 items-center w-full text-left bg-transparent border-0 pt-2 pr-3 pb-2 " +
    "pl-3 cursor-pointer text-sm text-inherit transition-[background-color] " +
    "duration-[var(--tree-duration)] ease-[var(--tree-ease)] hover:bg-hover " +
    "[.toolrun-group.is-open>&]:sticky [.toolrun-group.is-open>&]:top-0 " +
    "[.toolrun-group.is-open>&]:z-5 [.toolrun-group.is-open>&]:bg-panel " +
    "[.toolrun-group.is-open>&]:rounded-[calc(var(--tree-radius-lg)_-_1px)_calc(var(--tree-radius-lg)_-_1px)_0_0] " +
    "[.toolrun-group.is-open>&:hover]:bg-hover " +
    "[.toolrun-group.is-open>&.is-stuck]:w-[calc(100%_+_2px)] " +
    "[.toolrun-group.is-open>&.is-stuck]:ml-[-1px] [.toolrun-group.is-open>&.is-stuck]:rounded-none " +
    "[.toolrun-group.is-open>&.is-stuck]:border-t [.toolrun-group.is-open>&.is-stuck]:border-t-line " +
    "[.toolrun-group.is-open>&.is-stuck]:border-b [.toolrun-group.is-open>&.is-stuck]:border-b-line " +
    "[.toolrun-group.is-open>&.is-stuck]:shadow-md max-[720px]:[@media(hover:none)]:min-h-10",
  toolImage: "tool-image mt-2 mr-0 mb-2 ml-0",
  toolrunGroup: "toolrun-group [&.is-open]:overflow-visible",
  toolrunChev:
    "toolrun-chev text-dim w-3 shrink-0 [.terminal-toggle_&]:text-term-dim [.terminal-toggle_&]:w-3 " +
    "[.terminal-toggle_&]:shrink-0",
  toolrunSummary:
    "toolrun-summary font-mono text-ink whitespace-nowrap overflow-hidden text-ellipsis " +
    "[.toolrun.failed_&]:text-danger",
  toolrunCount: "toolrun-count ml-auto tabular-nums",
  toolrunBody: "toolrun-body flex flex-col gap-2 pt-0 pr-2 pb-2 pl-2",
  terminal:
    "terminal bg-term text-term-fg border border-term-line rounded-lg pt-2.5 pr-3 pb-2.5 pl-3 " +
    "font-mono text-xs [--tree-code-comment:var(--tree-code-dark-comment)] " +
    "[--tree-code-punctuation:var(--tree-code-dark-punctuation)] " +
    "[--tree-code-keyword:var(--tree-code-dark-keyword)] " +
    "[--tree-code-function:var(--tree-code-dark-function)] " +
    "[--tree-code-variable:var(--tree-code-dark-variable)] " +
    "[--tree-code-string:var(--tree-code-dark-string)] " +
    "[--tree-code-number:var(--tree-code-dark-number)] [--tree-code-type:var(--tree-code-dark-type)] " +
    "[&.err]:border-danger [&.pending]:border-dashed [&.pending]:border-term-dim",
  terminalCmd: "terminal-cmd text-term-cmd whitespace-nowrap overflow-hidden text-ellipsis",
  prompt: "prompt [.terminal-cmd_&]:text-term-prompt [.terminal-cmd_&]:mr-2",
  cmdArgs: "cmd-args [.terminal-cmd_&]:text-term-dim [.terminal-cmd_&]:ml-2 [.terminal-cmd_&]:text-2xs",
  terminalToggle:
    "terminal-toggle flex gap-1.5 items-center w-full text-left bg-transparent border-none pt-0 pr-0 " +
    "pb-0 pl-0 cursor-pointer text-inherit! font-[inherit] text-[length:inherit] " +
    "[font-weight:inherit] leading-[inherit]",
  cmdName: "cmd-name [.terminal-toggle:hover_&]:underline",
  cmdArgsFull: "cmd-args-full block whitespace-pre-wrap [overflow-wrap:anywhere] mt-1",
  terminalOut:
    "terminal-out mt-2 mr-0 mb-0 ml-0 pt-0 pr-0 pb-0 pl-0 whitespace-pre-wrap break-words " +
    "text-term-fg max-h-[320px] overflow-y-auto",
  codemodeCodeWrap: "codemode-code-wrap mt-2 mr-0 mb-0 ml-0 border border-term-line rounded-md overflow-hidden",
  codemodeLabel: "codemode-label pt-0.5 pr-2 pb-0.5 pl-2 text-2xs text-term-dim border-b border-b-term-line",
  codemodeCode:
    "codemode-code mt-0 mr-0 mb-0 ml-0 pt-1.5 pr-2 pb-1.5 pl-2 whitespace-pre-wrap break-words " +
    "text-term-fg font-mono text-xs leading-[1.6] max-h-[240px] overflow-y-auto",
  diff:
    "diff mt-2 mr-0 mb-0 ml-0 border border-term-line rounded-md overflow-hidden font-mono text-xs " +
    "leading-[1.6] max-h-[320px] overflow-y-auto",
  diffHead: "diff-head pt-1 pr-2.5 pb-1 pl-2.5 text-term-dim whitespace-pre-wrap break-words",
  diffPlain: "diff-plain pt-0.5 pr-2.5 pb-0.5 pl-2.5 text-term-dim whitespace-pre-wrap break-words",
  diffHunk:
    "diff-hunk pt-1 pr-2.5 pb-1 pl-2.5 text-term-cmd whitespace-pre-wrap break-words border-t " +
    "border-t-term-line",
  diffAdd: "diff-add pt-0.5 pr-2.5 pb-0.5 pl-2.5 text-term-add-fg bg-term-add whitespace-pre-wrap break-words",
  diffDel: "diff-del pt-0.5 pr-2.5 pb-0.5 pl-2.5 text-term-del-fg bg-term-del whitespace-pre-wrap break-words",
  diffCtx: "diff-ctx pt-0.5 pr-2.5 pb-0.5 pl-2.5 text-term-fg whitespace-pre-wrap break-words",
  subthreadText:
    "subthread-text text-sm whitespace-nowrap overflow-hidden text-ellipsis " +
    "[.dispatch-card_&]:text-sm [.subthread-row_&]:flex-1 [.subthread-row_&]:min-w-0",
  dispatchCard:
    "dispatch-card [&.dispatch-card]:border-l-3 [&.dispatch-card]:border-l-accent " +
    "[&.dispatch-card]:bg-panel",
  cardExpandHead:
    "card-expand-head flex items-center gap-2 w-full bg-transparent border-none pt-0 pr-0 pb-0 pl-0 " +
    "cursor-pointer text-inherit font-[inherit] text-[length:inherit] [font-weight:inherit] " +
    "leading-[inherit] text-left max-[720px]:[@media(hover:none)]:min-h-10",
  cardExpandBody:
    "card-expand-body mt-2 text-sm leading-[1.6] whitespace-pre-wrap break-words max-h-[320px] " +
    "overflow-y-auto",
  cardOpenBtn:
    "card-open-btn [&.card-open-btn]:flex [&.card-open-btn]:items-center [&.card-open-btn]:gap-2 " +
    "[&.card-open-btn]:flex-1 [&.card-open-btn]:min-w-0 [&.card-open-btn]:min-h-0 " +
    "[&.card-open-btn]:text-left [&.card-open-btn]:transition-[background-color,border-color] " +
    "[&.card-open-btn]:duration-[var(--tree-duration)] [&.card-open-btn]:ease-[var(--tree-ease)] " +
    "disabled:cursor-default hover:bg-accent-soft hover:rounded-sm " +
    "max-[720px]:[@media(hover:none)]:[&.card-open-btn]:min-h-10!",
  cardExpandToggle:
    "card-expand-toggle shrink-0 bg-transparent border border-line rounded-sm text-accent text-xs " +
    "leading-[1.4] pt-0.5 pr-2 pb-0.5 pl-2 cursor-pointer " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-accent-soft hover:border-accent " +
    "max-[720px]:[@media(hover:none)]:inline-flex max-[720px]:[@media(hover:none)]:items-center " +
    "max-[720px]:[@media(hover:none)]:justify-center max-[720px]:[@media(hover:none)]:min-h-10",
  subthreadKind: "subthread-kind text-dim",
  subthreadChev: "subthread-chev ml-auto text-dim shrink-0",
  subthreadRow: "subthread-row flex items-center gap-2 w-full",
  doneLine: "done-line flex items-center gap-2 w-full text-left",
  doneText:
    "done-text [.done-line_&]:flex-1 [.done-line_&]:min-w-0 [.done-line_&]:text-sm " +
    "[.done-line_&]:whitespace-nowrap [.done-line_&]:overflow-hidden [.done-line_&]:text-ellipsis",
  toolFailedLabel: "tool-failed-label ml-2",
  toolPendingLabel: "tool-pending-label ml-2",
  streamWithNav: "stream-with-nav relative",
  backToBottomDock: "back-to-bottom-dock sticky bottom-0 z-20 flex justify-end items-end h-0 pointer-events-none",
  backToBottom:
    "back-to-bottom pointer-events-auto inline-flex items-center gap-1 mb-3 min-w-10 min-h-10 pt-0 " +
    "pr-3 pb-0 pl-3 font-[inherit] text-xs [font-weight:inherit] leading-[1.4] text-ink bg-panel " +
    "border border-line rounded-full shadow-md cursor-pointer " +
    "transition-[background-color,border-color,color] duration-[var(--tree-duration)] " +
    "ease-[var(--tree-ease)] hover:bg-accent-soft hover:border-accent hover:text-accent " +
    "active:bg-accent-press focus-visible:outline-2 focus-visible:outline-accent " +
    "focus-visible:outline-offset-2 [@media(hover:none)]:mb-[calc(var(--tree-space-3)_+_56px)]",
  // 状态标记类：本身无样式，样式由基座常量的 [&.标记] / 祖先变体承载。
  streaming: "streaming",
  scrollSuper: "scroll-super",
  isPending: "is-pending",
  isOpen: "is-open",
  isFloat: "is-float",
  isOk: "is-ok",
  isOver: "is-over",
  isActive: "is-active",
  isStuck: "is-stuck",
  failed: "failed",
  err: "err",
  pending: "pending",
  statusSucceeded: "status-succeeded",
  statusFailed: "status-failed",
  statusPending: "status-pending",
  statusPaused: "status-paused",
  statusSuspended: "status-suspended",
} as const;
