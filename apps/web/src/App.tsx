import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link, NavLink, Navigate, Route, Routes, useLocation, useMatch } from "react-router";
import { notifications, useAlerts } from "./lib/alerts";
import { devUser } from "./lib/api";
import { useMe, useUIConfig } from "./lib/hooks";
import { setThemeChoice, themeChoice, type ThemeChoice } from "./lib/theme";
import { Button, Chevron, cx, inputCls, Panel, pillSelectCls, Popover, Spinner } from "./components/ui";
import { NewSessionPage } from "./pages/NewSession";
import { SessionList, SessionPage, useSessions } from "./pages/Session";
import { EnvironmentsPage } from "./pages/Environments";
import { CredentialsPage } from "./pages/Credentials";
import { SecretsPage } from "./pages/Secrets";
import { UsersPage } from "./pages/Users";
import { AuditPage } from "./pages/Audit";

function Logo() {
  return (
    <div className="flex items-center gap-2">
      <img src="/favicon.svg" alt="" className="size-6" />
      <span className="text-title">Cot</span>
    </div>
  );
}

function NavItem({ to, children }: { to: string; children: React.ReactNode }) {
  return (
    <NavLink
      to={to}
      className={({ isActive }) =>
        cx(
          "rounded-code px-2.5 py-1.5 transition-colors duration-150 hover:bg-fill", isActive && "bg-fill",
        )
      }
    >
      {children}
    </NavLink>
  );
}

function DevSwitcher() {
  const qc = useQueryClient();
  const cfg = useUIConfig();
  if (!cfg.data?.dev) return null;
  return (
    <label className="mt-3 block text-caption text-ink-soft">
      Dev build: act as
      <input
        defaultValue={devUser.get()}
        placeholder="(your unix user)"
        className={cx(inputCls, "mt-1")}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            devUser.set((e.target as HTMLInputElement).value.trim());
            qc.clear();
            location.assign("/");
          }
        }}
      />
    </label>
  );
}

function ThemeSelect() {
  const [choice, setChoice] = useState(themeChoice);
  return (
    <select
      aria-label="Theme"
      className={pillSelectCls}
      value={choice}
      onChange={(e) => {
        setThemeChoice(e.target.value as ThemeChoice);
        setChoice(e.target.value as ThemeChoice);
      }}
    >
      <option value="system">System</option>
      <option value="light">Light</option>
      <option value="dark">Dark</option>
    </select>
  );
}

function NotifySwitch() {
  const [on, setOn] = useState(notifications.on);
  const [blocked, setBlocked] = useState(notifications.blocked);
  return (
    <div>
      <label className="flex items-center justify-between gap-3">
        Notifications
        <input type="checkbox" checked={on} disabled={blocked} onChange={async (e) => { setOn(await notifications.set(e.target.checked)); setBlocked(notifications.blocked); }} />
      </label>
      <p className="text-caption text-ink-soft">{blocked ? "Your browser blocks them. Allow notifications for this page in its settings." : "When a session finishes or needs your approval."}</p>
    </div>
  );
}

// Signed in: follow all sessions, whatever page is open.
function Alerts() {
  const open = useMatch("/sessions/:id/*")?.params.id;
  useAlerts(useSessions().data, open);
  return null;
}

export function App() {
  const me = useMe();
  // Narrow windows show the rail or the page, not both.
  const [rail, setRail] = useState(false);
  const { key } = useLocation();
  useEffect(() => setRail(false), [key]);

  if (me.isLoading) {
    return (
      <div className="flex h-full items-center justify-center text-ink-soft">
        <Spinner />
      </div>
    );
  }
  if (me.error) {
    return (
      <div className="flex h-full items-center justify-center p-1.5">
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
    <div className="flex h-full flex-col gap-1.5 p-1.5 md:flex-row">
      <Alerts />
      <Panel className="flex items-center justify-between px-3 py-2 md:hidden">
        <Logo />
        <Button size="sm" aria-expanded={rail} onClick={() => setRail(!rail)}>{rail ? "Close" : "Sessions"}</Button>
      </Panel>
      <aside className={cx("min-h-0 flex-1 flex-col rounded-card bg-ground p-2 md:flex md:w-64 md:flex-none", rail ? "flex" : "hidden")}>
        <div className="flex items-center justify-between gap-2 pt-1 pr-1 pb-2 pl-2">
          <Logo />
          <Link to="/" className="inline-flex h-7 items-center rounded-pill bg-ink px-3 text-label text-on-ink transition duration-150 hover:opacity-88 active:scale-[0.97]">
            New session
          </Link>
        </div>
        <SessionList />
        <Popover panelClass="bottom-full left-0 mb-1.5 w-full p-1.5"
          buttonClass="mt-1 flex w-full items-center gap-2 rounded-tile px-2.5 py-2 text-left transition-colors duration-150 hover:bg-fill"
          button={
            <>
              <span className="min-w-0 flex-1 truncate text-label" data-testid="me">{u.display_name || u.id}</span>
              <Chevron open={false} className="-rotate-90 text-ink-soft" />
            </>
          }>
          {(close) => (
            <>
              <nav className="flex flex-col" onClick={close}>
                <NavItem to="/environments">Environments</NavItem>
                <NavItem to="/credentials">Credentials</NavItem>
                <NavItem to="/secrets">Secrets</NavItem>
                {u.role === "admin" && (
                  <>
                    <NavItem to="/users">Users</NavItem>
                    <NavItem to="/audit">Audit log</NavItem>
                  </>
                )}
              </nav>
              <div className="mt-1.5 space-y-2.5 border-t border-line px-2.5 pt-2.5 pb-1.5">
                <div className="flex items-center justify-between gap-3">Theme <ThemeSelect /></div>
                <NotifySwitch />
                <p className="text-caption text-ink-soft">Signed in as {u.id} ({u.role})</p>
                <DevSwitcher />
              </div>
            </>
          )}
        </Popover>
      </aside>
      <main className={cx("min-h-0 min-w-0 flex-1 md:block", rail && "hidden")}>
        <Routes>
          <Route path="/" element={<NewSessionPage />} />
          <Route path="/sessions/:id" element={<SessionPage />} />
          <Route path="/sessions/:id/changes" element={<SessionPage />} />
          <Route path="/sessions/:id/files" element={<SessionPage />} />
          <Route path="/sessions/:id/terminal" element={<SessionPage />} />
          <Route path="/environments" element={<EnvironmentsPage />} />
          <Route path="/credentials" element={<CredentialsPage />} />
          <Route path="/secrets" element={<SecretsPage />} />
          <Route path="/users" element={<UsersPage />} />
          <Route path="/audit" element={<AuditPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </div>
  );
}
