// 底栏后端状态与文案的唯一归口：灯色只由显式 backendState 决定，文案（backend）只负责展示。
// 旧实现用三条文案正则从展示文案反推灯色/空闲态——文案一改（走 i18n 后必改）灯就错，
// 把「状态」与「文案」拆开：状态由调用方显式给，判定只认状态。
// 文案帮工也放这里：onEvent 回调里的局部 `t` 是事件类型，底栏文案必须在模块级函数里包 t()。
import { t } from "../i18n";
import type { BackendState, Status, StatusInfo } from "../types";

// 底栏状态圆点四色（styles.css .status-dot 的语义钩子，契约不变）。
export type DotCls = "ok" | "busy" | "err" | "off";

// 状态→灯色（唯一真源）：停态灰、失败/不可达红、忙/重试蓝、空闲/提示/连接中绿。
// connecting 给 ok 而不是灰：灰是「未拉通」（live=false，供应商列表还空）那条独立口径，见下；
// 真跑到 connecting 时 live 恒 false，实际仍显灰，映射成 ok 只是让枚举语义不靠文案兜底。
const DOT_BY_STATE: Record<BackendState, DotCls> = {
  idle: "ok",
  notice: "ok",
  connecting: "ok",
  busy: "busy",
  retry: "busy",
  paused: "off",
  failed: "err",
  offline: "err",
};

// 取 status 的完整后端截面（含文案）而不是只取 state：契约上用签名声明「文案不参与判定」，
// 测试也能拿任意文案配同一 state 断言灯色不变。
export function backendDotCls(
  status: Pick<StatusInfo, "backendState" | "backend">,
  live: boolean,
): DotCls {
  // live=false=供应商列表还没拉到（旧 !live 口径），一律灰。
  if (!live) return "off";
  // 只认 status.backendState：status.backend 是译文产物，掺进判定灯色就会随语言/改写漂移。
  // 未知状态（越界脏值）落灰，不伪造绿/红。
  return DOT_BY_STATE[status.backendState] ?? "off";
}

// 空闲判定（底栏 idle 时只留圆点不显示文案）：只认 idle 本身，notice 等带文案的 ok 态必须显文案。
export function backendIsIdle(state: BackendState): boolean {
  return state === "idle";
}

// ---- 底栏文案（译文；各 hook 共用同一口径）----

export const connectedBackendText = (): string => t("connected（/api）");
export const failedBackendText = (): string => t("failed，见日志");

export const retryingBackendText = (attempt: number, max: number, delayMs: number): string =>
  t("重试中 {attempt}/{max}（{seconds} 秒后）", {
    attempt,
    max,
    seconds: (Math.max(0, delayMs) / 1000).toFixed(1),
  });

// thread.interrupted 四终态的 optimistic 底栏(状态, 文案)：paused/suspended 是可续跑停态（灯灰），
// interrupted/cancelled 是异常终态（记 failed）——文案走 i18n，不再把原始枚举喂给底栏。
export type StopStatus = Extract<Status, "cancelled" | "interrupted" | "paused" | "suspended">;
export const interruptedBackend = (stop: StopStatus): { state: BackendState; text: string } => {
  switch (stop) {
    case "paused":
      return { state: "paused", text: t("已暂停") };
    case "suspended":
      return { state: "paused", text: t("已挂起") };
    case "interrupted":
      return { state: "failed", text: t("已中断") };
    case "cancelled":
      return { state: "failed", text: t("已取消") };
  }
};
