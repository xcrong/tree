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
