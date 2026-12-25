// 前端国际化底座：中文原文即 key（zh 原样返回），英文译文分域放 i18n/en/*。
// 偏好存 localStorage tree.locale = system|zh|en；system 走浏览器语言自动判定
// （按顺序先命中的 zh*/en*；有语言信号但没 zh → en；无任何信号如单测环境 → zh）。
// 组件里要随切换即时重渲用 useT()（订阅 locale 变化），纯函数/回调里直接用 t()。
// 动态文案写成 t("前缀 {name} 后缀", { name })，key 必须是静态原文，别把变量拼进 key。
import { useCallback, useSyncExternalStore } from "react";
import { log } from "../log";
import { readString, writeString } from "../utils/appStorage";
import { setDocTitleBase } from "../utils/docTitle";
import en from "./en";

export type Locale = "zh" | "en";
export type LocalePref = "system" | Locale;
export type TParams = Record<string, string | number>;
export type TFn = (source: string, params?: TParams) => string;

export const LOCALE_KEY = "tree.locale";

function detectLocale(): Locale | null {
  const nav = typeof navigator === "undefined" ? undefined : navigator;
  if (!nav) return null;
  const list =
    Array.isArray(nav.languages) && nav.languages.length > 0
      ? [...nav.languages]
      : (nav.language ?? "") !== ""
        ? [nav.language]
        : [];
  if (list.length === 0) return null;
  for (const raw of list) {
    const l = String(raw).toLowerCase();
    if (l.startsWith("zh")) return "zh";
    if (l.startsWith("en")) return "en";
  }
  return "en";
}

export function resolveLocale(pref: LocalePref): Locale {
  if (pref === "zh" || pref === "en") return pref;
  return detectLocale() ?? "zh";
}

function loadPref(): LocalePref {
  const raw = readString(LOCALE_KEY);
  return raw === "zh" || raw === "en" ? raw : "system";
}

let currentPref: LocalePref = "system";
// 初值固定 zh（不在此处读盘/探 navigator）：单测与 SSR 不调 initLocale 时恒中文，渲染断言稳定。
let current: Locale = "zh";

export function getLocale(): Locale {
  return current;
}

export function getLocalePref(): LocalePref {
  return currentPref;
}

function hasKey(obj: TParams, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

function interpolate(text: string, params?: TParams): string {
  if (!params) return text;
  return text.replace(/\{(\w+)\}/g, (m, k) => (hasKey(params, k) ? String(params[k]) : m));
}

// 英文复数分叉：译文可写 "单数 | 复数"（两半都写占位符），按数量参数是否等于 1 取对应半边；
// 数量参数依次看 n / count / hit / frames / omitted（实际调用点传的计数键）。中文无复数形态，不分叉。
const PLURAL_KEYS = ["n", "count", "hit", "frames", "omitted"] as const;

function pickPlural(raw: string, params?: TParams): string {
  const i = raw.indexOf(" | ");
  if (i < 0) return raw;
  let count = Number.NaN;
  for (const k of PLURAL_KEYS) {
    if (params && hasKey(params, k)) {
      count = Number(params[k]);
      break;
    }
  }
  return count === 1 ? raw.slice(0, i) : raw.slice(i + 3);
}

export function translate(locale: Locale, source: string, params?: TParams): string {
  const text = locale === "zh" ? source : pickPlural(en[source] ?? source, params);
  return interpolate(text, params);
}

export const t: TFn = (source, params) => translate(current, source, params);

const listeners = new Set<() => void>();

function notify(): void {
  for (const cb of listeners) cb();
}

function subscribe(cb: () => void): () => void {
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
  };
}

function applyLocaleToDocument(): void {
  if (typeof document === "undefined") return;
  document.documentElement.lang = current === "zh" ? "zh-CN" : "en";
  // 标题只经 docTitle 合成（未读前缀不因切语言被冲掉）。
  setDocTitleBase(t("TreeAgent — 自托管、浏览器里的编码 Agent 调度台"));
}

/** 首屏调用（main.tsx）：读偏好 → 定 locale → 同步 html lang 与标题，抢在首帧渲染前。 */
export function initLocale(): void {
  currentPref = loadPref();
  current = resolveLocale(currentPref);
  applyLocaleToDocument();
}

export function setLocalePref(pref: LocalePref): void {
  const nextPref: LocalePref = pref === "zh" || pref === "en" ? pref : "system";
  currentPref = nextPref;
  writeString(LOCALE_KEY, nextPref);
  current = resolveLocale(nextPref);
  applyLocaleToDocument();
  notify();
  log.info("i18n.locale_changed", "界面语言已切换 locale=" + current, { pref: nextPref });
}

export function useLocale(): Locale {
  return useSyncExternalStore(subscribe, getLocale, getLocale);
}

export function useLocalePref(): LocalePref {
  return useSyncExternalStore(subscribe, getLocalePref, getLocalePref);
}

/** 组件里取翻译函数：订阅 locale 变化，切换语言时当前组件自动重渲。 */
export function useT(): TFn {
  const locale = useLocale();
  return useCallback<TFn>((source, params) => translate(locale, source, params), [locale]);
}
