import { useEffect, useRef, useState, type ImgHTMLAttributes } from "react";
import { createPortal } from "react-dom";
import Dialog from "./Dialog";
import { Icon } from "./icons";
import { useT } from "../i18n";
import ui from "./ui.module.css";
import streamStyles from "./stream.module.css";

// 图片放大预览：缩略图与原图是同一 URL，只是展示尺寸不同，故不另拉资源、不依赖后端。
// 弹窗行为（焦点陷阱 / Esc / 背景 inert / 焦点归还）复用 Dialog；仍 portal 到 body，
// 避开正文段落容器的 content-visibility/动画裁剪。视觉保留 .img-lightbox-mask（z-index 70
// 高于普通弹窗），面板 .img-lightbox-panel 用 display:contents 不破坏遮罩的 flex 居中。
// 只管单图全貌查看，不做轮播与手势缩放。

export function ImageLightbox({
  src,
  alt,
  onClose,
}: {
  src: string;
  alt: string;
  onClose: () => void;
}) {
  const t = useT();
  // Dialog 不管滚动锁：灯箱全屏时锁住页面滚动防穿透。
  useEffect(() => {
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.body.style.overflow = prevOverflow;
    };
  }, []);

  return createPortal(
    <Dialog
      open
      onRequestClose={onClose}
      label={alt ? t("图片预览：{alt}", { alt }) : t("图片预览")}
      maskClassName={streamStyles.imgLightboxMask}
      className={`${ui.dialog} ${streamStyles.imgLightboxPanel}`}
    >
      <button
        type="button"
        className={streamStyles.imgLightboxClose}
        onClick={onClose}
        aria-label={t("关闭图片预览")}
        title={t("关闭 (Esc)")}
      >
        <Icon name="close" size={18} />
      </button>
      <img
        className={streamStyles.imgLightboxImg}
        src={src}
        alt=""
        onClick={(e) => {
          e.stopPropagation();
          onClose();
        }}
      />
    </Dialog>,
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
  const t = useT();
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  if (!src) return null;
  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className={streamStyles.zoomableImgBtn}
        onClick={(e) => {
          // Markdown 里图片偶尔被外层链接包住，拦默认行为免得点图先在新标签跳走。
          e.preventDefault();
          setOpen(true);
        }}
        title={title ?? t("点击放大查看")}
        aria-label={alt ? t("放大查看图片：{alt}", { alt }) : t("放大查看图片")}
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
