// The theme choice. public/theme.js applies it, also before the app loads.

export type ThemeChoice = "system" | "light" | "dark";

declare global {
  interface Window { applyTheme: () => void }
}

export function themeChoice(): ThemeChoice {
  const v = localStorage.getItem("cot.theme");
  return v === "light" || v === "dark" ? v : "system";
}

export function setThemeChoice(c: ThemeChoice) {
  if (c === "system") localStorage.removeItem("cot.theme");
  else localStorage.setItem("cot.theme", c);
  window.applyTheme();
}

// Calls back when the visible theme changes. Returns a function to stop.
export function onThemeChange(f: () => void) {
  const o = new MutationObserver(f);
  o.observe(document.documentElement, { attributeFilter: ["data-theme"] });
  return () => o.disconnect();
}

const role = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(`--color-${name}`).trim();

// Hues for what a machine prints or reads: the terminal and the editor.
export const ansi = { yellow: "var(--color-code-yellow)", blue: "var(--color-code-blue)", magenta: "var(--color-code-magenta)", cyan: "var(--color-code-cyan)" };

// Colors for xterm, which cannot use CSS variables.
export function terminalTheme() {
  const hues = { red: role("diff-del"), green: role("diff-add"), yellow: role("code-yellow"), blue: role("code-blue"), magenta: role("code-magenta"), cyan: role("code-cyan") };
  // Programs print black and white as text on either background: both stay readable.
  const [black, white] = [role("machine-ink-soft"), role("ink-medium")];
  return {
    background: role("terminal"), foreground: role("machine-ink"), cursor: role("machine-ink"), cursorAccent: role("terminal"),
    selectionBackground: role("fill-hover"),
    black, white, ...hues,
    brightBlack: black, brightWhite: role("machine-ink"), brightRed: hues.red, brightGreen: hues.green, brightYellow: hues.yellow, brightBlue: hues.blue, brightMagenta: hues.magenta, brightCyan: hues.cyan,
  };
}
