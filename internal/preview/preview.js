// Runs first in every page of a preview (see proxy.go). The page believes it
// is at localhost in its sandbox; this keeps up that belief for its scripts.
(() => {
  const cfg = __CONFIG__;
  document.currentScript?.remove();

  // --- Requests to localhost mean the sandbox.
  const names = new Set(["localhost", "127.0.0.1", "0.0.0.0", "[::1]"]);
  // Returns the address in the preview, or null if the URL needs no change.
  const inPreview = (url) => {
    let u;
    try { u = new URL(url, document.baseURI); } catch { return null; }
    if (u.host === location.host || !names.has(u.hostname) || (u.protocol !== "http:" && u.protocol !== "ws:")) return null;
    const port = Number(u.port || 80);
    const ws = u.protocol === "ws:" ? location.origin.replace(/^http/, "ws") : location.origin;
    return ws + (port === cfg.target ? "" : cfg.ports + port) + u.pathname + u.search + u.hash;
  };
  const moved = (url) => inPreview(url) ?? url;

  const fetch0 = window.fetch;
  window.fetch = function fetch(input, init) {
    if (!(input instanceof Request)) return fetch0.call(this, moved(input), init);
    const to = inPreview(input.url);
    if (!to) return fetch0.call(this, input, init);
    const { method, headers, signal, cache, redirect, credentials, integrity, keepalive } = input;
    const same = { method, headers, signal, cache, redirect, credentials, integrity, keepalive };
    if (method === "GET" || method === "HEAD") return fetch0.call(this, to, { ...same, ...init });
    return input.blob().then((body) => fetch0.call(this, to, { ...same, body, ...init }));
  };
  const open0 = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function open(method, url, ...rest) { return open0.call(this, method, moved(url), ...rest); };
  for (const name of ["WebSocket", "EventSource"]) {
    window[name] = new Proxy(window[name], {
      construct: (target, [url, ...rest], self) => Reflect.construct(target, [moved(url), ...rest], self),
    });
  }
  const beacon0 = navigator.sendBeacon;
  if (beacon0) Navigator.prototype.sendBeacon = function sendBeacon(url, data) { return beacon0.call(this, moved(url), data); };

  // --- Cookies are shared with other previews: use the session's names.
  const cookie = Object.getOwnPropertyDescriptor(Document.prototype, "cookie");
  if (cookie) {
    Object.defineProperty(Document.prototype, "cookie", {
      configurable: true, enumerable: true,
      get() {
        return cookie.get.call(this).split("; ").filter((c) => c.startsWith(cfg.prefix)).map((c) => c.slice(cfg.prefix.length)).join("; ");
      },
      set(value) {
        const [pair, ...attrs] = String(value).split(";").map((s) => s.trim());
        const kept = attrs.filter((a) => !/^domain\s*=/i.test(a) && (location.protocol === "https:" || !/^(secure|partitioned)$/i.test(a)))
          .map((a) => (location.protocol !== "https:" && /^samesite\s*=\s*none$/i.test(a) ? "SameSite=Lax" : a));
        // Without "=" the text is the value of a cookie with no name.
        cookie.set.call(this, [cfg.prefix + pair, ...kept].join("; "));
      },
    });
  }
  // The newer API has no such hook; apps fall back to document.cookie.
  try { delete window.cookieStore; if (window.cookieStore) Object.defineProperty(window, "cookieStore", { value: undefined }); } catch { /* not there */ }

  // --- Cot's panel shows where the page is, and asks it to go back. Plain
  // history.back() would move Cot's own page when this one is at its start.
  if (window.parent === window) return;
  const tell = () => window.parent.postMessage( // only Cot may frame the page
    { cot: "preview", path: location.pathname + location.search + location.hash, back: !!window.navigation?.canGoBack }, "*");
  for (const name of ["pushState", "replaceState"]) {
    const f = history[name];
    history[name] = function (...args) { const r = f.apply(this, args); tell(); return r; };
  }
  for (const name of ["pageshow", "popstate", "hashchange"]) addEventListener(name, tell);
  addEventListener("message", (e) => {
    if (e.source !== window.parent || e.data?.cot !== "back") return;
    e.stopImmediatePropagation();
    if (window.navigation?.canGoBack) window.navigation.back();
  });
  tell();
})();
