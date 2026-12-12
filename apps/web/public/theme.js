// Sets the theme before the first paint. It is a file of its own because the
// content security policy allows no inline scripts. lib/theme.ts changes it.
(() => {
  const dark = matchMedia("(prefers-color-scheme: dark)");
  window.applyTheme = () => {
    let choice = null;
    try {
      choice = localStorage.getItem("cot.theme");
    } catch {
      // storage is blocked: follow the system
    }
    const root = document.documentElement;
    const theme = choice === "light" || choice === "dark" ? choice : dark.matches ? "dark" : "light";
    if (root.dataset.theme === theme) return;
    // Everything changes at once: hover transitions would lag behind.
    root.dataset.switching = "";
    root.dataset.theme = theme;
    getComputedStyle(root).color; // applies the styles now
    requestAnimationFrame(() => requestAnimationFrame(() => delete root.dataset.switching));
  };
  window.applyTheme();
  dark.addEventListener("change", window.applyTheme);
  window.addEventListener("storage", window.applyTheme);
})();
