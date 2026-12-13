import { useEffect, useState } from "react";
import { Link, Navigate, Route, Routes, useLocation, useMatch } from "react-router";
import { useAlerts, useCredentialAlerts } from "./lib/alerts";
import { ariaKeys, useCommands, useShortcut, withKeys } from "./lib/keys";
import { useMe } from "./lib/hooks";
import { Button, cx, Panel, Spinner } from "./components/ui";
import { Keyboard } from "./components/Keyboard";
import { NewSessionPage } from "./pages/NewSession";
import { SessionList, SessionPage, useSessions } from "./pages/Session";
import { DevSwitcher, rememberPage, SettingsNav, SettingsPage, settingsLink } from "./pages/Settings";

function GearIcon() {
  return (
    <svg viewBox="0 0 16 16" className="size-4" fill="none" stroke="currentColor" strokeWidth="1.3" aria-hidden>
      <circle cx="8" cy="8" r="2.2" />
      <path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M3.4 12.6l1.1-1.1M11.5 4.5l1.1-1.1" strokeLinecap="round" />
    </svg>
  );
}

function Logo() {
  return (
    <div className="flex items-center gap-2">
      <img src="/favicon.svg" alt="" className="size-6" />
      <span className="text-title">Cot</span>
    </div>
  );
}

// The pages that moved into Settings keep their old addresses, query included.
function Moved({ section }: { section: string }) {
  return <Navigate to={settingsLink(section) + useLocation().search} replace />;
}

// Signed in: follow all sessions, whatever page is open.
function Alerts() {
  const open = useMatch("/sessions/:id/*")?.params.id;
  useAlerts(useSessions().data, open);
  useCredentialAlerts();
  return null;
}

const RAIL = "cot.sidebar";
const WIDE = "(min-width: 48rem)"; // md

export function App() {
  const me = useMe();
  const loc = useLocation();
  const inSettings = loc.pathname.startsWith("/settings");
  useEffect(() => { if (!inSettings) rememberPage(loc.pathname + loc.search); }, [inSettings, loc.pathname, loc.search]);
  // Narrow windows show the rail or the page, not both.
  const [rail, setRail] = useState(false);
  const { key } = useLocation();
  useEffect(() => setRail(false), [key]);
  // Wide windows can hide it, and remember that.
  const [hidden, setHidden] = useState(() => localStorage.getItem(RAIL) === "hidden");
  useEffect(() => localStorage.setItem(RAIL, hidden ? "hidden" : "shown"), [hidden]);
  const sidebar = () => (matchMedia(WIDE).matches ? setHidden(!hidden) : setRail(!rail));
  const shown = matchMedia(WIDE).matches ? !hidden : rail;
  useShortcut("sidebar", sidebar, !!me.data);
  useCommands(me.data ? [{ id: "sidebar", label: shown ? "Hide the sidebar" : "Show the sidebar", group: "Appearance", keys: "sidebar", run: sidebar }] : []);

  if (me.isLoading) {
    return (
      <div data-tauri-drag-region className="flex h-full items-center justify-center text-ink-soft">
        <Spinner />
      </div>
    );
  }
  if (me.error) {
    return (
      <div data-tauri-drag-region className="flex h-full items-center justify-center p-1.5">
        <Panel className="max-w-lg p-7">
          <Logo />
          <h1 className="mt-6 text-display">You are not signed in to this Cot</h1>
          <p className="mt-4">{me.error.message}</p>
          {location.hostname !== "localhost" && location.hostname !== "127.0.0.1" ? (
            <p className="mt-3 text-ink-soft">Over Tailscale, Cot recognizes you by the account your device is signed in with.</p>
          ) : <>
          <p className="mt-3 text-ink-soft">
            Cot recognizes you by your account on this machine. Open the UI from a browser running as your user, or tunnel it:
          </p>
          <pre className="mt-3 overflow-x-auto rounded-tile bg-machine px-3 py-2.5 text-code text-machine-ink shadow-machine">ssh -L 7780:127.0.0.1:7780 you@host</pre>
          </>}
          <DevSwitcher />
        </Panel>
      </div>
    );
  }
  const u = me.data!;
  return (
    // The gaps between the panels move the window in the Mac app.
    <div data-tauri-drag-region data-rail={shown ? "shown" : "hidden"} className="flex h-full flex-col gap-1.5 p-1.5 md:flex-row">
      <Alerts />
      <Keyboard />
      <Panel data-tauri-drag-region="deep" className="flex items-center justify-between px-3 py-2 titlebar:pl-[78px] md:hidden">
        <Logo />
        <Button size="sm" aria-expanded={rail} aria-keyshortcuts={ariaKeys("sidebar")} title={withKeys(rail ? "Close" : "Open", "sidebar")} onClick={() => setRail(!rail)}>{rail ? "Close" : inSettings ? "Sections" : "Sessions"}</Button>
      </Panel>
      <aside className={cx("min-h-0 flex-1 flex-col rounded-card bg-ground p-2 md:w-64 md:flex-none", rail ? "flex" : "hidden", hidden ? "md:hidden" : "md:flex")}>
        {inSettings ? <SettingsNav /> : (
          <>
            <div data-tauri-drag-region="deep" className="flex items-center justify-between gap-2 pt-1 pr-1 pb-2 pl-2 titlebar:pl-[66px]">
              <Logo />
              <Link to="/" title={withKeys("New session", "newSession")} aria-keyshortcuts={ariaKeys("newSession")} className="inline-flex h-7 shrink-0 items-center rounded-pill bg-ink px-3 text-label whitespace-nowrap text-on-ink transition duration-150 hover:opacity-88 active:scale-[0.97]">
                New session
              </Link>
            </div>
            <SessionList />
          </>
        )}
        <Link to={settingsLink("general")} aria-label="Settings" data-testid="me"
          className={cx("mt-1 flex w-full items-center gap-2 rounded-tile px-2.5 py-2 transition-colors duration-150 hover:bg-fill", inSettings && "bg-fill")}>
          <span className="min-w-0 flex-1 truncate text-label">{u.display_name || u.id}</span>
          <GearIcon />
        </Link>
      </aside>
      <main className={cx("min-h-0 min-w-0 flex-1 md:block", rail && "hidden")}>
        <Routes>
          <Route path="/" element={<NewSessionPage />} />
          <Route path="/sessions/:id" element={<SessionPage />} />
          <Route path="/sessions/:id/changes" element={<SessionPage />} />
          <Route path="/sessions/:id/files" element={<SessionPage />} />
          <Route path="/sessions/:id/terminal" element={<SessionPage />} />
          <Route path="/settings" element={<Navigate to={settingsLink("general")} replace />} />
          <Route path="/settings/:section" element={<SettingsPage />} />
          {["environments", "credentials", "secrets", "users", "audit"].map((p) => (
            <Route key={p} path={`/${p}`} element={<Moved section={p} />} />
          ))}
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </div>
  );
}
