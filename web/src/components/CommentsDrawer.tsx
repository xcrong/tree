import { useEffect, useState } from "react";
import styles from "./CommentsDrawer.module.css";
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

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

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
    <div key={c.id} className={styles.item}>
      {editingId === c.id ? (
        <div className={styles.itemMain}>
          <span className={styles.excerpt}>{commentExcerptDisplay(c.excerpt)}</span>
          <textarea
            className={styles.editInput}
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
          className={styles.itemMain}
          title={c.excerpt}
          onClick={() => {
            onClose();
            ctx.jumpToComment(c.id);
          }}
        >
          <span className={styles.excerpt}>{commentExcerptDisplay(c.excerpt)}</span>
          <span className={styles.body}>{c.body}</span>
        </button>
      )}
      <div className={styles.meta}>
        <span className={styles.time}>{timeText(c.createdAt)}</span>
        <span className={styles.actions}>
          {editingId === c.id ? (
            <>
              <button
                type="button"
                className={styles.action}
                disabled={editSaving || editDraft.trim() === ""}
                onClick={() => void saveEdit(c.id)}
              >
                {editSaving ? t("保存中…") : t("保存")}
              </button>
              <button type="button" className={styles.action} disabled={editSaving} onClick={() => setEditingId(null)}>
                {t("取消")}
              </button>
            </>
          ) : (
            <button
              type="button"
              className={styles.action}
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
            className={styles.action}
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
          <button type="button" className={styles.action} onClick={() => void ctx.update(c.id, { status: "resolved" })}>
            {t("已解决")}
          </button>
          {confirmId === c.id ? (
            <span className={styles.confirm}>
              {t("确认删除？")}
              <button
                type="button"
                className={`${styles.action} ${styles.isDanger}`}
                onClick={() => {
                  setConfirmId(null);
                  void ctx.remove(c.id);
                }}
              >
                {t("删除")}
              </button>
              <button type="button" className={styles.action} onClick={() => setConfirmId(null)}>
                {t("取消")}
              </button>
            </span>
          ) : (
            <button type="button" className={styles.action} onClick={() => setConfirmId(c.id)}>
              {t("删除")}
            </button>
          )}
        </span>
      </div>
    </div>
  );

  return (
    <>
      <div className={styles.mask} onClick={onClose} aria-hidden="true" />
      <aside className={styles.drawer} aria-label={t("批注")}>
        <div className={styles.head}>
          <span className={styles.title}>{t("批注 {count}", { count: open.length })}</span>
          <button type="button" className={styles.close} onClick={onClose} aria-label={t("关闭")}>
            <Icon name="close" size={16} />
          </button>
        </div>
        <div className={styles.list}>
          {open.length === 0 ? (
            <p className={styles.empty}>{t("没有未解决的批注")}</p>
          ) : (
            open.map(renderItem)
          )}
        </div>
      </aside>
    </>
  );
}
