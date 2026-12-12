import { useQueryClient } from "@tanstack/react-query";
import { Link, NavLink, Navigate, Route, Routes } from "react-router";
import { devUser } from "./lib/api";
import { useMe, useUIConfig } from "./lib/hooks";
import { cx, Spinner } from "./components/ui";
import { NewSessionPage } from "./pages/NewSession";
import { SessionList, SessionPage } from "./pages/Session";
import { TemplatesPage } from "./pages/Templates";
import { CredentialsPage } from "./pages/Credentials";
import { UsersPage } from "./pages/Users";
import { AuditPage } from "./pages/Audit";

function Logo() {
  return (
    <div className="flex items-center gap-2 px-3 py-4">
      <svg viewBox="0 0 32 32" className="size-7" aria-hidden>
        <rect width="32" height="32" rx="7" fill="#111827" />
        <rect x="6" y="9" width="9" height="14" rx="2" fill="#34d399" />
        <rect x="17" y="9" width="9" height="14" rx="2" fill="#38bdf8" />
      </svg>
      <span className="text-[15px] font-semibold tracking-tight">Twinbox</span>
    </div>
  );
}

function NavItem({ to, children }: { to: string; children: React.ReactNode }) {
  return (
    <NavLink
      to={to}
      className={({ isActive }) =>
        cx(
          "flex items-center gap-2 rounded-md px-3 py-1.5 text-sm",
          isActive ? "bg-slate-800 text-slate-50" : "text-slate-400 hover:bg-slate-800/60 hover:text-slate-200",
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
    <div className="mt-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-2">
      <label className="block text-[10px] font-semibold uppercase tracking-wide text-amber-300">Dev build: act as</label>
      <input
        defaultValue={devUser.get()}
        placeholder="(your unix user)"
        className="mt-1 w-full rounded border border-amber-500/30 bg-slate-950 px-2 py-1 text-xs"
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            devUser.set((e.target as HTMLInputElement).value.trim());
            qc.clear();
            location.assign("/");
          }
        }}
      />
    </div>
  );
}

export function App() {
  const me = useMe();
  if (me.isLoading) {
    return (
      <div className="flex h-full items-center justify-center text-slate-400">
        <Spinner />
      </div>
    );
  }
  if (me.error) {
    return (
      <div className="flex h-full items-center justify-center p-6">
        <div className="max-w-lg rounded-xl border border-slate-800 bg-slate-900 p-6">
          <Logo />
          <h1 className="mt-2 text-base font-semibold">You are not signed in to this Twinbox</h1>
          <p className="mt-2 text-sm text-slate-400">{me.error.message}</p>
          <p className="mt-3 text-sm text-slate-400">
            Twinbox recognizes you by your account on this machine. Open the UI from a browser running as your user, or
            tunnel it: <code className="rounded bg-slate-800 px-1">ssh -L 7780:127.0.0.1:7780 you@host</code>.
          </p>
          <DevSwitcher />
        </div>
      </div>
    );
  }
  const u = me.data!;
  return (
    <div className="flex h-full">
      <aside className="flex w-64 shrink-0 flex-col border-r border-slate-800 bg-slate-950/60 px-2">
        <Logo />
        <Link to="/" className="mb-2 rounded-md bg-sky-600 px-3 py-1.5 text-center text-sm font-medium text-white hover:bg-sky-500">
          New session
        </Link>
        <div className="px-3 pb-1 pt-2 text-[10px] font-semibold uppercase tracking-wider text-slate-500">Sessions</div>
        <SessionList />
        <nav className="mt-2 flex flex-col gap-0.5 border-t border-slate-800 pt-2">
          <NavItem to="/templates">Templates</NavItem>
          <NavItem to="/credentials">Credentials</NavItem>
          {u.role === "admin" && (
            <>
              <div className="mt-4 px-3 pb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-500">Admin</div>
              <NavItem to="/users">Users</NavItem>
              <NavItem to="/audit">Audit log</NavItem>
            </>
          )}
        </nav>
        <div className="mt-2 border-t border-slate-800 px-2 py-3">
          <div className="text-sm font-medium text-slate-200">{u.display_name || u.id}</div>
          <div className="text-xs text-slate-500">
            {u.id} · {u.role}
          </div>
          <DevSwitcher />
        </div>
      </aside>
      <main className="min-w-0 flex-1 overflow-hidden">
        <Routes>
          <Route path="/" element={<NewSessionPage />} />
          <Route path="/sessions/:id" element={<SessionPage />} />
          <Route path="/sessions/:id/changes" element={<SessionPage />} />
          <Route path="/sessions/:id/terminal" element={<SessionPage />} />
          <Route path="/templates" element={<TemplatesPage />} />
          <Route path="/credentials" element={<CredentialsPage />} />
          <Route path="/users" element={<UsersPage />} />
          <Route path="/audit" element={<AuditPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </div>
  );
}
