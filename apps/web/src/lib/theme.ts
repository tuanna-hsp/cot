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
export const ansi = { yellow: "#ecb776", blue: "#8ab4f8", magenta: "#c8a8ee", cyan: "#7fcfc9" };

// Colors for xterm, which cannot use CSS variables.
export function terminalTheme() {
  return {
    background: role("terminal"), foreground: role("machine-ink"), cursor: role("machine-ink"), cursorAccent: role("terminal"),
    selectionBackground: role("machine-line"),
    black: "#2b2a28", red: role("diff-del"), green: role("diff-add"), ...ansi, white: "#c2c0b6",
    brightBlack: role("machine-ink-soft"), brightRed: "#f7ab9b", brightGreen: "#93e2a7", brightYellow: "#f4cd9a", brightBlue: "#adcbfb", brightMagenta: "#dcc6f5", brightCyan: "#a5e0dc", brightWhite: role("machine-ink"),
  };
}
