import { useState } from "react";

// State that survives leaving the page, until the browser tab is closed.
export function useDraft<T>(key: string, empty: T): [T, (v: T | ((old: T) => T)) => void] {
  const k = `cot.draft.${key}`;
  const [value, setValue] = useState<T>(() => {
    try {
      return JSON.parse(sessionStorage.getItem(k) ?? "") as T;
    } catch {
      return empty;
    }
  });
  return [value, (v) => setValue((old) => {
    const next = v instanceof Function ? v(old) : v;
    if (Array.isArray(next) ? next.length : next) sessionStorage.setItem(k, JSON.stringify(next));
    else sessionStorage.removeItem(k);
    return next;
  })];
}
