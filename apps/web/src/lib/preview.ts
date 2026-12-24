// Where a preview is: a port of the session and a path in the app.
export type Place = { port: number; path: string };

const localhost = /^(?:http:\/\/)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])?(?::?(\d{1,5}))?(\/.*|[?#].*)?$/i;

// Reads an address such as "3000", "localhost:3000/a" or, with a port already
// chosen, "/a". Null if it is not an address in the session.
export function parsePlace(text: string, port?: number): Place | null {
  const m = localhost.exec(text.trim());
  if (!m || !text.trim()) return null;
  const at = m[1] ? Number(m[1]) : port;
  if (!at || at > 65535) return null;
  const path = m[2] ?? "/";
  return { port: at, path: path.startsWith("/") ? path : `/${path}` };
}

// The page's own path in the preview, as the app knows it. Requests to other
// ports of the session go through /__cot/port/.
export function placeOf(path: string, port: number): Place {
  const m = /^\/__cot\/port\/(\d+)(.*)$/.exec(path);
  return m ? { port: Number(m[1]), path: m[2] || "/" } : { port, path };
}

export const placeText = (p: Place) => `localhost:${p.port}${p.path === "/" ? "" : p.path}`;

// The last place is kept while the tab is open.
const key = (session: string) => `cot.preview.${session}`;
export function savedPlace(session: string): Place | null {
  try { return JSON.parse(sessionStorage.getItem(key(session)) ?? "null"); } catch { return null; }
}
export function savePlace(session: string, p: Place | null) {
  if (p) sessionStorage.setItem(key(session), JSON.stringify(p));
  else sessionStorage.removeItem(key(session));
}
