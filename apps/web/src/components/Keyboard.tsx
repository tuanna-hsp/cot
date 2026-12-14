import { useEffect, useMemo, useRef, useState } from "react";
import { useMatch, useNavigate } from "react-router";
import { shortcuts, useCommands, useDesktopCommand, usePaletteCommands, useShortcut, type PaletteCommand, type Shortcut } from "../lib/keys";
import { useMe } from "../lib/hooks";
import { setThemeChoice } from "../lib/theme";
import { ordered, useSessions } from "../pages/Session";
import { settingsLink, settingsSections } from "../pages/Settings";
import { cx, floatCls, Kbd, Modal } from "./ui";

// The command palette, the list of shortcuts, and the shortcuts that work on
// every page.

// Every word of the query is somewhere in the label or its group.
const fits = (c: PaletteCommand, words: string[]) => {
  const hay = `${c.label} ${c.group}`.toLowerCase();
  return words.every((w) => hay.includes(w));
};
// The label starting with the query first.
const rank = (c: PaletteCommand, q: string) => (c.label.toLowerCase().startsWith(q) ? 0 : 1);

// Before typing: what people come for, which is this page's actions and other
// sessions. Settings such as the model or the theme wait for a query.
const quiet = new Set(["Options", "Appearance", "Help"]);
const first = ["Session", "Git", "Sessions", "Go to", "Message"];
const RECENT = 8;
function browse(commands: PaletteCommand[]) {
  const at = (c: PaletteCommand) => { const i = first.indexOf(c.group); return i < 0 ? first.length : i; };
  let sessions = 0;
  return commands.filter((c) => !quiet.has(c.group) && (c.group !== "Sessions" || sessions++ < RECENT)).sort((a, b) => at(a) - at(b));
}

function Palette({ commands, onClose }: { commands: PaletteCommand[]; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState("");
  const [pick, setPick] = useState(0);
  useEffect(() => {
    const d = ref.current!;
    const before = document.activeElement as HTMLElement | null;
    d.showModal();
    return () => { d.close(); before?.focus(); };
  }, []);
  const q = query.trim().toLowerCase();
  const found = useMemo(() => {
    if (!q) return browse(commands);
    const words = q.split(/\s+/).filter(Boolean);
    return commands.filter((c) => fits(c, words)).sort((a, b) => rank(a, q) - rank(b, q));
  }, [commands, q]);
  const sel = Math.min(pick, found.length - 1);
  useEffect(() => { list.current?.querySelector("[aria-selected=true]")?.scrollIntoView({ block: "nearest" }); }, [sel]);
  const run = (c: PaletteCommand) => { onClose(); requestAnimationFrame(() => c.run()); };
  return (
    <dialog ref={ref} aria-modal="true" aria-label="Command palette"
      className={cx(floatCls, "mx-auto mt-[12vh] w-[calc(100%-2rem)] max-w-xl overflow-hidden p-0 outline-none backdrop:bg-scrim")}
      onCancel={(e) => { e.preventDefault(); onClose(); }}
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <input autoFocus role="combobox" aria-expanded aria-controls="palette-list" aria-label="Command"
        aria-activedescendant={sel >= 0 ? `palette-${sel}` : undefined}
        className="w-full border-b border-line bg-transparent px-4 py-3 text-prose outline-none" placeholder="Type a command or a session"
        value={query} onChange={(e) => { setQuery(e.target.value); setPick(0); }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return;
          const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
          if (step && found.length) { e.preventDefault(); setPick((sel + step + found.length) % found.length); }
          else if (e.key === "Enter" && found[sel]) { e.preventDefault(); run(found[sel]); }
          else if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); onClose(); }
        }} />
      <ul ref={list} id="palette-list" role="listbox" aria-label="Commands" className="max-h-[min(24rem,60vh)] overflow-y-auto p-1.5">
        {found.length === 0 && <li className="px-2.5 py-2 text-ink-soft">No command matches.</li>}
        {found.map((c, i) => (
          <li key={`${c.group}-${c.id}`} id={`palette-${i}`} role="option" aria-selected={i === sel}
            className={cx("flex cursor-pointer items-center gap-3 rounded-code px-2.5 py-1.5", i === sel ? "bg-fill-hover" : "hover:bg-fill")}
            onMouseMove={() => i !== sel && setPick(i)} onMouseDown={(e) => { e.preventDefault(); run(c); }}>
            <span className="min-w-0 flex-1 truncate">{c.label}</span>
            {c.keys && <Kbd keys={shortcuts[c.keys].keys} />}
            <span className="shrink-0 text-caption text-ink-soft">{c.group}</span>
          </li>
        ))}
      </ul>
    </dialog>
  );
}

const groups: Shortcut["group"][] = ["General", "Session", "Message", "Approval", "Changes", "Files"];

function Help({ onClose }: { onClose: () => void }) {
  const list: Shortcut[] = Object.values(shortcuts);
  return (
    <Modal title="Keyboard shortcuts" onClose={onClose} wide>
      <p className="mb-4 text-ink-soft">Single keys work while you are not typing. Press Esc in the message box to stop typing.</p>
      {/* Groups flow into columns as the window allows, never split. */}
      <div className="gap-x-10 sm:columns-2 lg:columns-3">
        {groups.map((g) => (
          <section key={g} className="mb-5 break-inside-avoid last:mb-0">
            <h3 className="mb-1.5 text-label">{g}</h3>
            <dl className="space-y-1">
              {list.filter((s) => s.group === g).map((s) => (
                <div key={s.label} className="flex items-center justify-between gap-3">
                  <dt className="text-ink-medium">{s.label}</dt>
                  <dd><Kbd keys={s.keys} /></dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </Modal>
  );
}

const order = ["Session", "Message", "Git", "Options", "Go to", "Sessions", "Appearance", "Help"];

// Signed in: the shortcuts and commands of every page.
export function Keyboard() {
  const nav = useNavigate();
  const admin = useMe().data?.role === "admin";
  const sessions = ordered(useSessions().data ?? []);
  const open = useMatch("/sessions/:id/*")?.params.id;
  const [shown, setShown] = useState<"palette" | "help" | null>(null);
  const commands = usePaletteCommands();

  // The address changes before the page does: quick presses count from it.
  const current = () => /^\/sessions\/([^/]+)/.exec(location.pathname)?.[1];
  const step = (by: number) => {
    if (!sessions.length) return;
    const at = sessions.findIndex((s) => s.id === current());
    const next = at < 0 ? (by > 0 ? 0 : sessions.length - 1) : Math.min(sessions.length - 1, Math.max(0, at + by));
    nav(`/sessions/${sessions[next].id}`);
  };
  const waiting = () => {
    const list = sessions.filter((s) => s.status === "waiting_permission");
    if (!list.length) return;
    const at = list.findIndex((s) => s.id === current());
    nav(`/sessions/${list[(at + 1) % list.length].id}`);
  };
  const palette = () => setShown((s) => (s === "palette" ? null : "palette"));
  useShortcut("palette", palette);
  useDesktopCommand("palette", palette);
  useDesktopCommand("help", () => setShown("help"));
  useShortcut("help", () => setShown("help"));
  useShortcut("newSession", () => nav("/"));
  useShortcut("settings", () => nav(settingsLink("general")));
  useDesktopCommand("settings", () => nav(settingsLink("general")));
  useShortcut("nextSession", () => step(1));
  useShortcut("prevSession", () => step(-1));
  useShortcut("waiting", waiting);
  // Without a search box, the palette searches.
  useShortcut("search", () => setShown("palette"));

  useCommands([
    { id: "new", label: "New session", group: "Go to", keys: "newSession", run: () => nav("/") },
    { id: "automations", label: "Automations", group: "Go to", run: () => nav("/automations") },
    ...(sessions.some((s) => s.status === "waiting_permission") ? [{ id: "waiting", label: "Next session waiting on you", group: "Go to", keys: "waiting" as const, run: waiting }] : []),
    ...settingsSections(admin).map((s) => ({ id: `settings-${s.id}`, label: `Settings: ${s.label}`, group: "Go to", run: () => nav(settingsLink(s.id)) })),
    { id: "help", label: "Keyboard shortcuts", group: "Help", keys: "help", run: () => setShown("help") },
    ...(["system", "light", "dark"] as const).map((t) => ({ id: `theme-${t}`, label: `Theme: ${t[0].toUpperCase()}${t.slice(1)}`, group: "Appearance", run: () => setThemeChoice(t) })),
    ...sessions.filter((s) => s.id !== open).map((s) => ({ id: `session-${s.id}`, label: s.title || "New session", group: "Sessions", run: () => nav(`/sessions/${s.id}`) })),
  ]);

  // The page's own commands first.
  const list = useMemo(() => {
    const at = (c: PaletteCommand) => { const i = order.indexOf(c.group); return i < 0 ? order.length : i; };
    return [...commands].sort((a, b) => at(a) - at(b));
  }, [commands]);

  if (shown === "palette") return <Palette commands={list} onClose={() => setShown(null)} />;
  if (shown === "help") return <Help onClose={() => setShown(null)} />;
  return null;
}
