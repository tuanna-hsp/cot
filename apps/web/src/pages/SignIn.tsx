import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Button, ErrorText, Panel } from "../components/ui";

// The desktop app's web view cannot sign in with Google itself (Google
// refuses embedded browsers), so it hands the sign-in to the system browser.
const inDesktopApp = () => "__TAURI_INTERNALS__" in window;

async function authCall<T>(path: string, body?: unknown): Promise<{ status: number; data: T }> {
  const res = await fetch(path, {
    method: "POST",
    headers: { "X-Cot-Request": "1", "Content-Type": "application/json" },
    body: JSON.stringify(body ?? {}),
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (res.status >= 400) throw new Error(data?.error ?? `Cot answered ${res.status}`);
  return { status: res.status, data };
}

type Handoff = { id: string; code: string; secret: string; url: string };

function DesktopSignIn() {
  const qc = useQueryClient();
  const [h, setH] = useState<Handoff | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [busy, setBusy] = useState(false);
  const live = useRef(true);
  useEffect(() => () => { live.current = false; }, []);

  const start = async () => {
    setError(null);
    setBusy(true);
    try {
      const { data } = await authCall<Handoff>("/auth/handoff");
      setH(data);
      window.open(data.url, "_blank"); // the app opens other windows in the system browser
      while (live.current) {
        await new Promise((r) => setTimeout(r, 2000));
        const { status } = await authCall<unknown>("/auth/handoff/poll", { id: data.id, secret: data.secret });
        if (status === 200) {
          await qc.invalidateQueries({ queryKey: ["whoami"] });
          return;
        }
      }
    } catch (e) {
      if (live.current) { setError(e as Error); setH(null); }
    } finally {
      if (live.current) setBusy(false);
    }
  };

  if (h) {
    return (
      <>
        <p className="mt-4">Finish signing in in your browser. When it asks, check that it shows this code:</p>
        <div className="mt-4 font-mono text-display tracking-wider">{h.code}</div>
        <p className="mt-4 text-ink-soft">
          The browser did not open? <a className="underline" href={h.url} target="_blank" rel="noreferrer">Open the sign-in page</a>.
        </p>
      </>
    );
  }
  return (
    <>
      <p className="mt-4">Sign in with your Google account. Cot opens your browser for it.</p>
      <ErrorText error={error} />
      <Button className="mt-5" variant="primary" busy={busy} onClick={start}>Sign in with Google</Button>
    </>
  );
}

// Shown on a Cot that is open outside the tailnet, to people not signed in.
export function SignInPage({ logo }: { logo: ReactNode }) {
  return (
    <div data-tauri-drag-region className="flex h-full items-center justify-center p-1.5">
      <Panel className="w-full max-w-md p-7">
        {logo}
        <h1 className="mt-6 text-display">Sign in to Cot</h1>
        {inDesktopApp() ? <DesktopSignIn /> : (
          <>
            <p className="mt-4">Sign in with the Google account that an admin added for you.</p>
            <Button className="mt-5" variant="primary" onClick={() => location.assign("/auth/google")}>Sign in with Google</Button>
          </>
        )}
      </Panel>
    </div>
  );
}

export async function signOut() {
  await authCall("/auth/signout");
  location.assign("/");
}
