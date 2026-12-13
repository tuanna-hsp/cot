import { useEffect, useRef, useSyncExternalStore } from "react";

// Keyboard shortcuts and the commands of the palette. One listener serves
// every shortcut, so that they all follow the same rules: keys without a
// modifier wait while the user types, nothing works behind a dialog, and the
// terminal and the file editor keep their keys unless a shortcut says so.

export const mac = /mac/i.test(navigator.platform);

type Where = "fields" | "terminal";
export type Shortcut = {
  keys: string; // "mod+k", "shift+?", "g w" (one after the other); mod is ⌘ on a Mac, else Ctrl
  label: string;
  group: "General" | "Session" | "Message" | "Approval" | "Changes" | "Files";
  // Also while typing in a field, and in the terminal or the file editor.
  in?: Where[];
};

// The list the help shows. Components bind handlers to these by id.
export const shortcuts = {
  palette: { keys: "mod+k", label: "Command palette", group: "General", in: mac ? ["fields", "terminal"] : ["fields"] },
  help: { keys: "shift+?", label: "Keyboard shortcuts", group: "General" },
  newSession: { keys: "n", label: "New session", group: "General" },
  nextSession: { keys: "j", label: "Next session", group: "General" },
  prevSession: { keys: "k", label: "Previous session", group: "General" },
  waiting: { keys: "g w", label: "Next session waiting on you", group: "General" },
  settings: { keys: "g s", label: "Settings", group: "General" },
  search: { keys: "/", label: "Search sessions", group: "General" },
  // Ctrl+B is the shell's on Linux and Windows.
  sidebar: { keys: "mod+b", label: "Show or hide the sidebar", group: "General", in: mac ? ["fields", "terminal"] : ["fields"] },
  changes: { keys: "mod+shift+g", label: "Open or close Changes", group: "Session", in: ["fields", "terminal"] },
  files: { keys: "mod+shift+e", label: "Open or close Files", group: "Session", in: ["fields", "terminal"] },
  terminal: { keys: "ctrl+`", label: "Open or close Terminal", group: "Session", in: ["fields", "terminal"] },
  compose: { keys: "c", label: "Write a message", group: "Message" },
  model: { keys: "mod+/", label: "Choose the model", group: "Message", in: ["fields"] },
  stop: { keys: "escape", label: "Stop the agent", group: "Message", in: ["fields"] },
  allow: { keys: "mod+enter", label: "Allow", group: "Approval", in: ["fields"] },
  deny: { keys: "mod+backspace", label: "Deny", group: "Approval", in: ["fields"] },
  nextFile: { keys: "]", label: "Next file", group: "Changes" },
  prevFile: { keys: "[", label: "Previous file", group: "Changes" },
  // The file editor handles it; listed for the help and the Save button.
  save: { keys: "mod+s", label: "Save the file", group: "Files" },
} satisfies Record<string, Shortcut>;
export type ShortcutId = keyof typeof shortcuts;

const all: Record<ShortcutId, Shortcut> = shortcuts;

// --- matching

const named: Record<string, string> = { escape: "Escape", enter: "Enter", backspace: "Backspace", tab: "Tab" };
// Layout-independent where the character depends on Shift or Option.
const codes: Record<string, string> = { "`": "Backquote", "/": "Slash", "[": "BracketLeft", "]": "BracketRight", ".": "Period" };
const codeOf = (k: string) => (/^[a-z]$/.test(k) ? `Key${k.toUpperCase()}` : /^\d$/.test(k) ? `Digit${k}` : codes[k]);

function matches(e: KeyboardEvent, combo: string) {
  const parts = combo.split("+");
  const key = parts.pop()!;
  const want = { ctrl: false, meta: false, alt: false, shift: false };
  for (const p of parts) {
    if (p === "mod") want[mac ? "meta" : "ctrl"] = true;
    else want[p as keyof typeof want] = true;
  }
  if (e.ctrlKey !== want.ctrl || e.metaKey !== want.meta || e.altKey !== want.alt || e.shiftKey !== want.shift) return false;
  if (named[key]) return e.key === named[key];
  return e.key.toLowerCase() === key || e.code === codeOf(key);
}

// --- handlers

type Handler = (e: KeyboardEvent) => unknown; // false: not handled here
const handlers = new Map<ShortcutId, Handler[]>();

const typing = (t: Element | null) => !!t?.matches("input, select, textarea, [contenteditable], [contenteditable] *");
const machine = (t: Element | null) => !!t?.closest(".xterm, .cm-editor");
export const dialogOpen = () => !!document.querySelector("[aria-modal=true]");

// The shortcut a key, or the key after "g", is for; first and second are
// the steps of a two-key shortcut.
function find(e: KeyboardEvent, first: string | null) {
  for (const [id, s] of Object.entries(all) as [ShortcutId, Shortcut][]) {
    const steps = s.keys.split(" ");
    if (first ? steps.length === 2 && steps[0] === first && matches(e, steps[1]) : steps.length === 1 && matches(e, steps[0])) {
      if (handlers.get(id)?.length) return id;
    }
  }
  return null;
}
const starts = (e: KeyboardEvent) => Object.values(all).some((s) => s.keys.includes(" ") && matches(e, s.keys.split(" ")[0]));

// Whether a key in the terminal belongs to Cot rather than to the shell.
export function forCot(e: KeyboardEvent) {
  return Object.entries(all).some(([id, s]) => s.in?.includes("terminal") && !s.keys.includes(" ") && matches(e, s.keys) && handlers.get(id as ShortcutId)?.length);
}

let pending: { key: string; at: number } | null = null;

function onKey(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing || e.repeat) return;
  const t = e.target instanceof Element ? e.target : null;
  if (dialogOpen()) return;
  const first = pending && performance.now() - pending.at < 1500 ? pending.key : null;
  pending = null;
  const id = find(e, first);
  if (!id) {
    if (!first && !typing(t) && !machine(t) && starts(e)) pending = { key: e.key.toLowerCase(), at: performance.now() };
    return;
  }
  const s = all[id];
  if (machine(t) && !s.in?.includes("terminal")) return;
  if (typing(t) && !machine(t) && !s.in?.includes("fields")) return;
  const list = handlers.get(id)!;
  // The newest handler first, as with nested pages.
  for (let i = list.length - 1; i >= 0; i--) {
    if (list[i](e) !== false) {
      e.preventDefault();
      return;
    }
  }
}

let listening = false;

// Binds a handler while the component is mounted and enabled.
export function useShortcut(id: ShortcutId, handler: Handler, enabled = true) {
  const ref = useRef(handler);
  ref.current = handler;
  useEffect(() => {
    if (!enabled) return;
    if (!listening) { window.addEventListener("keydown", onKey); listening = true; }
    const h: Handler = (e) => ref.current(e);
    handlers.set(id, [...(handlers.get(id) ?? []), h]);
    return () => { handlers.set(id, handlers.get(id)!.filter((x) => x !== h)); };
  }, [id, enabled]);
}

// --- labels

const glyph: Record<string, string> = mac
  ? { mod: "⌘", ctrl: "⌃", alt: "⌥", shift: "⇧", enter: "↵", backspace: "⌫", escape: "Esc" }
  : { mod: "Ctrl", ctrl: "Ctrl", alt: "Alt", shift: "Shift", enter: "↵", backspace: "⌫", escape: "Esc" };

// Modifiers in the order Macs print them: ⌃⌥⇧⌘. Ctrl+Shift elsewhere.
const order = mac ? ["ctrl", "alt", "shift", "mod"] : ["mod", "ctrl", "alt", "shift"];

// The keys as they are printed on the keyboard, one entry for each step.
export function keyCaps(combo: string): string[][] {
  return combo.split(" ").map((step) => {
    const parts = step.split("+");
    const key = parts.pop()!;
    // "?" says Shift by itself.
    const mods = (key === "?" ? parts.filter((p) => p !== "shift") : parts).sort((a, b) => order.indexOf(a) - order.indexOf(b));
    return [...mods.map((p) => glyph[p]), glyph[key] ?? key.toUpperCase()];
  });
}

export const keyText = (id: ShortcutId) => keyCaps(all[id].keys).map((s) => s.join(mac ? "" : "+")).join(" then ");

// For aria-keyshortcuts.
export function ariaKeys(id: ShortcutId) {
  const names: Record<string, string> = { mod: mac ? "Meta" : "Control", ctrl: "Control", alt: "Alt", shift: "Shift", enter: "Enter", backspace: "Backspace", escape: "Escape" };
  return all[id].keys.split(" ").map((step) => step.split("+").map((p) => names[p] ?? p.toUpperCase()).join("+")).join(" ");
}

// "Changes (⌘⇧G)", for text.
export const withKeys = (text: string, id: ShortcutId) => `${text} (${keyText(id)})`;

// Props for a control's tooltip (see Tooltips in ui.tsx), with its keys.
export const tip = (label: string, id?: ShortcutId) => ({
  "data-tip": label,
  ...(id && { "data-tip-keys": id, "aria-keyshortcuts": ariaKeys(id) }),
});

// --- commands of the palette

export type PaletteCommand = { id: string; label: string; group: string; keys?: ShortcutId; run: () => void };

const sources = new Map<symbol, PaletteCommand[]>();
const listeners = new Set<() => void>();
let snapshot: PaletteCommand[] = [];
const changed = () => {
  snapshot = [...sources.values()].flat();
  listeners.forEach((l) => l());
};

// Offers commands in the palette while the component is mounted. The list may
// change on every render; only the label and the place in it are compared.
export function useCommands(list: PaletteCommand[]) {
  const key = useRef(Symbol()).current;
  const runs = useRef(list);
  runs.current = list;
  const shape = list.map((c) => `${c.id}\u0000${c.label}\u0000${c.group}`).join("\u0001");
  useEffect(() => {
    sources.set(key, runs.current.map((c, i) => ({ ...c, run: () => runs.current[i]?.run() })));
    changed();
    return () => { sources.delete(key); changed(); };
  }, [key, shape]);
}

export function usePaletteCommands() {
  return useSyncExternalStore((l) => { listeners.add(l); return () => listeners.delete(l); }, () => snapshot);
}

// The desktop app's menu asks for these, and so do buttons of the page.
export const runCommand = (name: "palette" | "help" | "settings") => window.dispatchEvent(new CustomEvent("cot:command", { detail: name }));
export function useDesktopCommand(name: string, run: () => void) {
  const ref = useRef(run);
  ref.current = run;
  useEffect(() => {
    const on = (e: Event) => (e as CustomEvent).detail === name && ref.current();
    window.addEventListener("cot:command", on);
    return () => window.removeEventListener("cot:command", on);
  }, [name]);
}
