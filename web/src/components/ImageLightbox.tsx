import { useEffect, useRef, useState, type ImgHTMLAttributes } from "react";
import { createPortal } from "react-dom";
import { Icon } from "./icons";

// 图片放大预览：缩略图与原图是同一 URL，只是展示尺寸不同，故不另拉资源、不依赖后端。
// 结构沿用设置弹窗的遮罩模式（点遮罩关），但挂 portal 到 body，避开正文段落容器的
// content-visibility/动画裁剪；只管单图全貌查看，不做轮播与手势缩放。

export function ImageLightbox({
  src,
  alt,
  onClose,
}: {
  src: string;
  alt: string;
  onClose: () => void;
}) {
  const closeBtnRef = useRef<HTMLButtonElement>(null);
  // 调用方多传内联 onClose，关门回调只认挂载那一刻的引用，免得每次渲染重绑监听/重抢焦点。
  const onCloseRef = useRef(onClose);
  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.isComposing) onCloseRef.current();
    };
    document.addEventListener("keydown", onKey);
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    closeBtnRef.current?.focus();
    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prevOverflow;
    };
  }, []);

  return createPortal(
    <div
      className="img-lightbox-mask"
      role="dialog"
      aria-modal="true"
      aria-label={alt ? `图片预览：${alt}` : "图片预览"}
      onClick={() => onCloseRef.current()}
    >
      <button
        ref={closeBtnRef}
        type="button"
        className="img-lightbox-close"
        onClick={() => onCloseRef.current()}
        aria-label="关闭图片预览"
        title="关闭 (Esc)"
      >
        <Icon name="close" size={18} />
      </button>
      <img
        className="img-lightbox-img"
        src={src}
        alt=""
        onClick={(e) => {
          e.stopPropagation();
          onCloseRef.current();
        }}
      />
    </div>,
    document.body,
  );
}

// 可点击缩略图：语义按钮包裹，键盘可达（Enter/Space 原生触发），hover 提示可放大。
export function ZoomableImage({
  src,
  alt = "",
  title,
  ...rest
}: ImgHTMLAttributes<HTMLImageElement> & { src: string }) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  if (!src) return null;
  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className="zoomable-img-btn"
        onClick={(e) => {
          // Markdown 里图片偶尔被外层链接包住，拦默认行为免得点图先在新标签跳走。
          e.preventDefault();
          setOpen(true);
        }}
        title={title ?? "点击放大查看"}
        aria-label={alt ? `放大查看图片：${alt}` : "放大查看图片"}
      >
        <img src={src} alt="" {...rest} />
      </button>
      {open && (
        <ImageLightbox
          src={src}
          alt={alt}
          onClose={() => {
            setOpen(false);
            triggerRef.current?.focus();
          }}
        />
      )}
    </>
  );
}
