import type { ButtonHTMLAttributes, HTMLAttributes, InputHTMLAttributes, ReactNode } from "react";
import { Button as BaseButton } from "@base-ui/react/button";
import { Input as BaseInput } from "@base-ui/react/input";

// Tailwind 原语层（渐进迁移）：行为走 Base UI，皮肤走 Tailwind 工具类，
// 取值全部经 @theme inline 映射到 --tree-* token（styles/tailwind.css），
// 与 ui.module.css 三态按钮/badge/card/input 同口径。新代码用这里，
// 旧 ui.* 类随触碰逐步迁过来。

const focusRing = "focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2";
const btnBase =
  "inline-flex min-h-8 cursor-pointer items-center justify-center gap-1 rounded-md px-3 py-1.5 font-[inherit] text-sm leading-normal transition disabled:cursor-default disabled:opacity-45";

export type ButtonVariant = "primary" | "ghost" | "danger";

const buttonVariants: Record<ButtonVariant, string> = {
  primary:
    "border border-transparent bg-accent font-semibold text-panel shadow-sm hover:brightness-[0.93] active:translate-y-px active:brightness-[0.88]",
  ghost: "border border-line bg-transparent text-ink hover:border-accent hover:bg-accent-soft active:bg-accent-press",
  danger:
    "border border-line bg-transparent text-dim hover:border-danger hover:bg-danger-bg hover:text-danger data-[armed]:border-danger data-[armed]:bg-danger data-[armed]:text-panel",
};

export function Button({
  variant = "ghost",
  armed,
  className = "",
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant; armed?: boolean }) {
  return (
    <BaseButton
      className={`${btnBase} ${buttonVariants[variant]} ${focusRing} ${className}`}
      data-armed={armed || undefined}
      {...props}
    />
  );
}

export function IconButton({
  danger,
  className = "",
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { danger?: boolean }) {
  return (
    <BaseButton
      className={`inline-flex min-h-7 min-w-7 cursor-pointer items-center justify-center rounded-md border border-transparent px-1.5 py-0.5 text-xs leading-normal text-dim transition hover:border-line hover:bg-accent-press hover:text-ink disabled:cursor-default disabled:opacity-45 ${danger ? "hover:bg-danger-bg hover:text-danger" : ""} ${focusRing} ${className}`}
      {...props}
    />
  );
}

export type BadgeTone = "ok" | "danger" | "warn" | "accent" | "neutral" | "waiting";

const badgeTones: Record<BadgeTone, string> = {
  ok: "bg-ok-bg text-ok",
  danger: "bg-danger-bg text-danger",
  warn: "border-warn text-warn",
  accent: "bg-accent-soft text-accent",
  neutral: "bg-badge text-dim",
  waiting: "bg-waiting-bg text-waiting",
};

export function Badge({
  tone = "neutral",
  className = "",
  children,
}: {
  tone?: BadgeTone;
  className?: string;
  children: ReactNode;
}) {
  return (
    <span
      className={`shrink-0 rounded-sm border border-transparent px-1.5 py-px text-2xs leading-[1.4] whitespace-nowrap tabular-nums ${badgeTones[tone]} ${className}`}
    >
      {children}
    </span>
  );
}

export function Card({ className = "", ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={`rounded-lg border border-line bg-panel p-3 shadow-sm ${className}`} {...props} />;
}

export function Input({ className = "", ...props }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <BaseInput
      className={`min-h-9 w-full max-w-full min-w-0 rounded-md border border-line bg-panel px-2 py-1.5 font-[inherit] text-sm text-ink transition outline-none focus:border-accent focus:shadow-[var(--tree-focus-ring)] disabled:cursor-not-allowed disabled:bg-[var(--tree-input-disabled-bg)] disabled:text-dim max-[720px]:text-md ${className}`}
      {...props}
    />
  );
}

// ui.module.css 迁移：跨组件共享原语类名常量（Tailwind 工具类串）。
// 键名与旧 CSS Module 驼峰键一致，调用点只换 import 来源；组合语义
// （btn+isPrimary、badge+isOk 等）由各串自带完整声明保证，顺序无关。
const btnReset = "cursor-pointer border-none bg-transparent p-0 font-[inherit] text-inherit";
const btnPrimaryCls =
  "inline-flex min-h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent bg-accent px-3 py-1.5 font-[inherit] text-sm leading-normal font-semibold text-panel shadow-sm transition hover:brightness-[0.93] active:translate-y-px active:brightness-[0.88] disabled:cursor-default disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2";
const btnGhostCls =
  "inline-flex min-h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-line bg-transparent px-3 py-1.5 font-[inherit] text-sm leading-normal text-ink transition hover:border-accent hover:bg-accent-soft active:bg-accent-press disabled:cursor-default disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2";
const btnDangerCls =
  "inline-flex min-h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-line bg-transparent px-3 py-1.5 font-[inherit] text-sm leading-normal text-dim transition hover:border-danger hover:bg-danger-bg hover:text-danger disabled:cursor-default disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2";
const iconBtnCls =
  "inline-flex min-h-7 min-w-7 cursor-pointer items-center justify-center rounded-md border border-transparent bg-transparent px-1.5 py-0.5 text-xs leading-normal text-dim transition hover:border-line hover:bg-accent-press hover:text-ink active:border-line active:bg-accent-press active:text-ink active:brightness-[0.94] disabled:cursor-default disabled:opacity-45 max-[720px]:pointer-coarse:min-h-10 max-[720px]:pointer-coarse:min-w-10";
const badgeBase =
  "shrink-0 rounded-sm border border-transparent px-1.5 py-px text-2xs leading-[1.4] whitespace-nowrap tabular-nums";

export const ui = {
  srOnly: "sr-only",
  badge: badgeBase,
  isOk: "bg-ok-bg text-ok",
  setBadgeOk: `${badgeBase} bg-ok-bg text-ok`,
  // 徽标 danger 色只取配色；isDanger 是按钮串（btnDangerCls 带 min-h-8=32px、py-1.5 定高），
  // 混进徽标会把整行撑高，别拿它当徽标色。
  isBadgeDanger: badgeTones.danger,
  isDanger: btnDangerCls,
  isWarn: "border-warn text-warn-text",
  setBadgeWarn: `${badgeBase} border-warn text-warn-text`,
  isAccent: "bg-accent-soft text-accent",
  setBadgeUp: `${badgeBase} bg-accent-soft text-accent`,
  isNeutral: "bg-badge text-dim",
  setKind: `${badgeBase} bg-badge text-dim`,
  isSquare: "inline-flex h-[18px] min-w-[18px] items-center justify-center border-line px-1! py-0! leading-none! font-semibold",
  btn: `${btnReset} min-h-7 focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2`,
  iconBtn: iconBtnCls,
  isIcon: iconBtnCls,
  danger: "hover:bg-danger-bg hover:text-danger",
  card: "rounded-lg border border-line bg-panel px-4 py-3 shadow-sm",
  cardTitle: "mb-2 text-sm leading-normal font-semibold tracking-[0.01em] text-dim",
  dialogMask:
    "fixed inset-0 z-50 bg-mask backdrop-blur-[2px] animate-[dialog-mask-in_var(--tree-duration)_var(--tree-ease)] max-[720px]:p-2",
  dialog:
    "fixed top-1/2 left-1/2 z-51 max-h-[85vh] w-full max-w-[min(720px,calc(100vw-var(--tree-space-5)*2))] -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl border border-line border-t-2 border-t-grass bg-panel p-4 shadow-lg animate-[dialog-in_var(--tree-duration)_var(--tree-ease)] motion-reduce:animate-none max-[720px]:max-h-[calc(100dvh-var(--tree-space-4))] max-[720px]:p-3",
  isPrimary: btnPrimaryCls,
  btnPrimary: btnPrimaryCls,
  isGhost: btnGhostCls,
  btnGhost: btnGhostCls,
  btnDanger: btnDangerCls,
  armed: "border-danger bg-danger text-panel hover:bg-danger hover:text-panel hover:brightness-90",
  setH: "m-0 text-lg leading-normal font-[650] tracking-[-0.01em]",
  setSection:
    "flex min-w-0 flex-col gap-2 border-t border-line pt-3 first-of-type:border-t-0 first-of-type:pt-0",
  setSectionHead: "flex flex-wrap items-center justify-between gap-2",
  setNote: "m-0 text-xs leading-normal text-dim",
  setEmpty: "flex flex-col items-start gap-2 py-3 text-sm leading-normal text-dim",
  setError: "text-xs leading-normal break-words whitespace-pre-wrap text-danger",
  setRow: "flex flex-wrap items-center gap-2",
  setList: "flex min-w-0 flex-col gap-2",
  setCard:
    "flex min-w-0 flex-col gap-1 rounded-lg border border-line bg-panel p-3 shadow-sm transition-colors",
  setMono: "font-mono",
  setInput:
    "min-h-9 w-full max-w-full min-w-0 rounded-md border border-line bg-panel px-2 py-1.5 font-[inherit] text-sm leading-normal text-ink transition outline-none focus:border-accent focus:shadow-[var(--tree-focus-ring)] disabled:cursor-not-allowed disabled:bg-input-disabled disabled:text-dim max-[720px]:text-md",
} as const;
