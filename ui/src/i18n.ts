import { useSyncExternalStore } from "react";
import zhCN from "./locales/zh-CN.json" with { type: "json" };

export type Language = "en" | "zh-CN";

const storage = typeof window === "undefined" ? null : window.localStorage;
const html = typeof document === "undefined" ? null : document.documentElement;
const saved = storage?.getItem("lowpath.language");
let language: Language = saved === "en" || saved === "zh-CN"
  ? saved
  : typeof navigator !== "undefined" && navigator.language.toLowerCase().startsWith("zh") ? "zh-CN" : "en";
const listeners = new Set<() => void>();
html?.setAttribute("lang", language);
const messages: Record<string, string> = zhCN;
const patterns = Object.entries(messages).filter(([key]) => /\{\d+\}/.test(key) && /[a-z]{2}/i.test(key)).map(([key, value]) => ({
  expression: new RegExp("^" + key.split(/(\{\d+\})/).map(part => /^\{\d+\}$/.test(part)
    ? "([\\s\\S]*?)" : part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("") + "$"),
  value,
}));

export function getLanguage(): Language { return language; }

export function setLanguage(next: Language): void {
  if (next === language) return;
  language = next;
  storage?.setItem("lowpath.language", next);
  html?.setAttribute("lang", next);
  for (const listener of listeners) listener();
}

export function useLanguage(): Language {
  return useSyncExternalStore(listener => {
    listeners.add(listener);
    return () => { listeners.delete(listener); };
  }, getLanguage);
}

// Keep message keys and parameters separate: addresses, process names and
// user-entered values must survive translation unchanged.
export function t(key: string | null | undefined, values: readonly (string | number)[] = []): string {
  if (key == null) return "";
  let text = language === "zh-CN" ? messages[key] ?? key : key;
  if (language === "zh-CN" && text === key && values.length === 0) {
    for (const pattern of patterns) {
      const match = key.match(pattern.expression);
      if (match) return pattern.value.replace(/\{(\d+)\}/g, (_, i: string) => match[Number(i) + 1] ?? "");
    }
  }
  return text.replace(/\{(\d+)\}/g, (token, i: string) => String(values[Number(i)] ?? token));
}
