import { useState } from "react";
import { Dialog as BaseDialog } from "@base-ui/react/dialog";
import type { CommentInfo } from "../types";
import { useT } from "../i18n";
import { useCommentsContext } from "./CommentsContext";
import { insertQuoteIntoThread } from "./tailInsert";
import { commentExcerptDisplay } from "./quoteText";
import { Icon } from "./icons";

// 批注右侧抽屉：只显示未标记解决的批注（待办清单口径，解决一条少一条），
// 长会话/Super Tree 里批注不再淹没在历史中。点击定位原文并高亮（jumpToComment
// 内含未加载分页逐页懒加载）；编辑/已解决/删除与边注卡片同口径。
function timeText(raw: string): string {
  const ms = Date.parse(raw);
  if (!Number.isFinite(ms)) return "";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export default function CommentsDrawer({
  threadId,
  onClose,
}: {
  threadId: string;
  onClose: () => void;
}) {
  const t = useT();
  const ctx = useCommentsContext();
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editDraft, setEditDraft] = useState("");
  const [editSaving, setEditSaving] = useState(false);
  const [confirmId, setConfirmId] = useState<string | null>(null);


  const open = (ctx?.comments ?? []).filter((c) => c.status === "open");
  if (!ctx) return null;

  const saveEdit = async (id: string) => {
    const body = editDraft.trim();
    if (body === "" || editSaving) return;
    setEditSaving(true);
    try {
      const saved = await ctx.update(id, { body });
      if (saved) setEditingId(null);
    } finally {
      setEditSaving(false);
    }
  };

  const renderItem = (c: CommentInfo) => (
    <div key={c.id} className="flex flex-col gap-2 rounded-lg border border-line bg-base p-3 transition hover:border-accent-line">
      {editingId === c.id ? (
        <div className="flex w-full cursor-pointer flex-col gap-2 rounded-sm text-left focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2">
          <span className="line-clamp-2 border-l-[3px] border-accent-line pl-2 text-xs leading-normal whitespace-pre-wrap break-words text-ink-2">{commentExcerptDisplay(c.excerpt)}</span>
          <textarea
            className="w-full resize-y rounded-md border border-line bg-panel p-2 font-[inherit] text-sm leading-[1.6] text-ink outline-none focus:border-accent focus:shadow-[var(--tree-focus-ring)]"
            value={editDraft}
            autoFocus
            rows={3}
            aria-label={t("编辑评论正文")}
            onChange={(e) => setEditDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void saveEdit(c.id);
              } else if (e.key === "Escape") {
                setEditingId(null);
              }
            }}
          />
        </div>
      ) : (
        <button
          type="button"
          className="flex w-full cursor-pointer flex-col gap-2 rounded-sm text-left focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2"
          title={c.excerpt}
          onClick={() => {
            onClose();
            ctx.jumpToComment(c.id);
          }}
        >
          <span className="line-clamp-2 border-l-[3px] border-accent-line pl-2 text-xs leading-normal whitespace-pre-wrap break-words text-ink-2">{commentExcerptDisplay(c.excerpt)}</span>
          <span className="text-sm leading-[1.6] whitespace-pre-wrap break-words text-ink">{c.body}</span>
        </button>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-2xs text-faint">{timeText(c.createdAt)}</span>
        <span className="ml-auto inline-flex flex-wrap items-center gap-2">
          {editingId === c.id ? (
            <>
              <button
                type="button"
                className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline"
                disabled={editSaving || editDraft.trim() === ""}
                onClick={() => void saveEdit(c.id)}
              >
                {editSaving ? t("保存中…") : t("保存")}
              </button>
              <button type="button" className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline" disabled={editSaving} onClick={() => setEditingId(null)}>
                {t("取消")}
              </button>
            </>
          ) : (
            <button
              type="button"
              className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline"
              onClick={() => {
                setConfirmId(null);
                setEditingId(c.id);
                setEditDraft(c.body);
              }}
            >
              {t("编辑")}
            </button>
          )}
          <button
            type="button"
            className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline"
            onClick={() =>
              insertQuoteIntoThread(threadId, {
                text: c.excerpt,
                comment: c.body,
                commentId: c.id,
                anchor: c.anchor,
              })
            }
          >
            {t("插入编辑框")}
          </button>
          <button type="button" className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline" onClick={() => void ctx.update(c.id, { status: "resolved" })}>
            {t("已解决")}
          </button>
          {confirmId === c.id ? (
            <span className="inline-flex items-center gap-2 text-xs text-dim">
              {t("确认删除？")}
              <button
                type="button"
                className="cursor-pointer text-xs leading-normal text-danger hover:underline"
                onClick={() => {
                  setConfirmId(null);
                  void ctx.remove(c.id);
                }}
              >
                {t("删除")}
              </button>
              <button type="button" className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline" onClick={() => setConfirmId(null)}>
                {t("取消")}
              </button>
            </span>
          ) : (
            <button type="button" className="cursor-pointer text-xs leading-normal text-accent hover:underline disabled:cursor-not-allowed disabled:opacity-45 disabled:no-underline" onClick={() => setConfirmId(c.id)}>
              {t("删除")}
            </button>
          )}
        </span>
      </div>
    </div>
  );

  return (
    <BaseDialog.Root open onOpenChange={(next) => { if (!next) onClose(); }}>
        <BaseDialog.Portal keepMounted>
        <BaseDialog.Backdrop className="fixed inset-0 z-40 bg-mask" />
        <BaseDialog.Popup
          aria-label={t("批注")}
          className="fixed top-0 right-0 z-[41] flex h-dvh w-[min(360px,92vw)] flex-col border-l border-line bg-panel shadow-lg outline-none"
        >
          <div className="flex items-center gap-2 border-b border-line px-4 py-3">
            <span className="flex-1 text-md font-bold text-ink">{t("批注 {count}", { count: open.length })}</span>
            <button
              type="button"
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md border border-transparent text-dim transition hover:bg-hover hover:text-ink"
              onClick={onClose}
              aria-label={t("关闭")}
            >
              <Icon name="close" size={16} />
            </button>
          </div>
          <div className="flex flex-1 flex-col gap-3 overflow-y-auto px-4 py-3">
            {open.length === 0 ? (
              <p className="m-0 text-sm text-dim">{t("没有未解决的批注")}</p>
            ) : (
              open.map(renderItem)
            )}
          </div>
        </BaseDialog.Popup>
      </BaseDialog.Portal>
    </BaseDialog.Root>
  );
}
