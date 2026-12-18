// Thin client for cotd's /api/v1. Identity comes from the connection
// (the browser's local uid); dev builds can impersonate users for testing.

export type User = {
  id: string;
  unix_uid?: number;
  tailscale_login?: string;
  signin_email?: string;
  display_name?: string;
  git_name?: string;
  git_email?: string;
  role: "admin" | "member";
  status: string;
  max_running_sandboxes: number;
  created_at: string;
  signed_in?: boolean; // whoami only: through Google sign-in
};

export type Runner = {
  id: string;
  name: string;
  mode: "embedded" | "remote";
  os: string;
  arch: string;
  status: "online" | "offline";
  last_seen_at: string;
  addr?: string;
  users: string[] | null;
  error?: string;
};

// An invitation no machine has used yet.
export type PendingRunner = { name: string; users: string[] | null; created_by: string; expires_at: string };

export type RunnerInvite = { name: string; server?: string; token: string; expires_at: string; version?: string };

// The environment every new session uses unless another is picked.
export const defaultEnvironment = "default";

export type Environment = {
  id: string;
  name: string;
  setup_script: string; // runs as root in a new build
  setup_timeout: number; // seconds
  startup_script: string; // runs in each session
  startup_timeout: number; // seconds
  egress_mode: "open" | "allowlist";
  egress_allow: string[];
  maintainers: string[]; // none: only admins
  created_by: string;
  created_at: string;
  updated_by?: string;
  updated_at?: string;
};

export type Secret = {
  scope: "team" | "environment" | "personal";
  environment?: string;
  name: string;
  hosts?: string[]; // a network secret: sessions hold a stand-in, sent as the value to these hosts only
  updated_by: string;
  updated_at: string;
};

export type Skill = {
  scope: "global" | "personal";
  name: string;
  description: string;
  body: string;
  files: { path: string; size: number }[]; // beside SKILL.md, from an upload
  updated_by: string;
  updated_at: string;
};

export type NameValue = { name: string; value: string };

export type MCPServer = {
  scope: "global" | "personal";
  name: string;
  type: "stdio" | "http";
  command?: string;
  args?: string[];
  env?: NameValue[];
  url?: string;
  headers?: NameValue[];
  updated_by: string;
  updated_at: string;
};

export type AutomationSpec = {
  environment: string;
  harness: string;
  repos?: RepoPick[];
  mode_id?: string;
  config?: Record<string, string>;
  prompt: string;
};

export type AutomationRun = {
  id: number;
  automation_id: string;
  session_id?: string;
  session_status?: Session["status"]; // missing once the session is deleted
  trigger: "schedule" | "manual" | "github" | "slack";
  detail?: string; // the event, such as "Pull request #12 opened by octocat"
  error?: string;
  started_at: string;
};

export type Trigger = "schedule" | "github" | "slack";

export type GitHubTrigger = {
  events: string[]; // "<event>.<action>", see githubEvents
  repo?: string;
  label?: string;
  branch?: string;
  phrase?: string;
};

export type SlackTrigger = {
  channels?: string[];
  users?: string[];
};

export type Automation = {
  id: string;
  name: string;
  trigger: Trigger;
  trigger_config: { github?: GitHubTrigger; slack?: SlackTrigger };
  // Where GitHub or Slack sends events; url is empty while Cot has no public
  // address.
  hook?: { url: string; has_secret: boolean; has_bot_token?: boolean };
  schedule: string; // cron; empty for event triggers
  timezone: string;
  enabled: boolean;
  spec: AutomationSpec;
  next_run_at?: string;
  runs: AutomationRun[]; // newest first
  created_at: string;
  updated_at: string;
};


export type GitHubRepo = { full_name: string; private: boolean; default_branch: string; pushed_at: string };
// Either repo (owner/name or an https URL) or path (a folder in the sandbox).
export type RepoPick = { repo?: string; path?: string; branch?: string };

type ConfigChoice = { value: string; name: string; description?: string };
export type ConfigOption = {
  id: string;
  name: string;
  category?: string;
  type: string;
  currentValue: string;
  options?: (ConfigChoice | { name: string; options: ConfigChoice[] })[];
};
export type HarnessOptions = Record<string, { config?: ConfigOption[]; modes?: { currentModeId: string; availableModes: Mode[] } }>;
export type Usage = { used: number; size: number };
export type Command = { name: string; description?: string };

export type PullRequest = {
  number: number;
  url: string;
  title: string;
  state: "open" | "draft" | "merged" | "closed";
  head?: string;
  checks: { passed: number; failed: number; pending: number };
};
export type RepoChanges = {
  path: string;
  name: string;
  github?: string;
  remote?: string;
  branch: string;
  base: string;
  on_base: boolean;
  head?: string;
  uncommitted: number;
  ahead: number;
  unpushed: number;
  pushed: boolean;
  files: number;
  additions: number;
  deletions: number;
  patch: string;
  truncated?: boolean;
  last_commit?: string;
  commits?: string;
  pr?: PullRequest;
  error?: string;
};
export type Changes = { repos: RepoChanges[]; files: number; additions: number; deletions: number };

// What deleting a session would lose.
export type Work = {
  shared?: boolean; // other (older) sessions use the same files, so they are kept
  known: boolean;
  repos: { path: string; branch?: string; uncommitted: number; unpushed: number; stashes: number }[];
};

export type Harness = {
  id: string;
  display_name: string;
  strategy: string;
  login_hint?: string;
  login_cmd?: string[]; // Cot can run its sign-in
  acp_command?: string[];
  optional?: boolean; // also works without the credential
  skills_dir?: string; // the agent loads skills
  egress?: string[]; // hosts it needs, which every allowlist includes
  inject?: boolean; // sessions hold a stand-in; Cot adds the token on the way to egress hosts
};

// Agents that an environment can have or lack. The echo agent is part of Cot.
export const installable = (h: Harness) => !!h.acp_command?.length && h.strategy !== "none";

export type AuthStatus = Harness & {
  connection?: { status: string; account_label?: string; last_verified_at?: string; updated_at: string };
  checkable?: boolean; // Cot can ask the provider whether the key works
  quota?: { pools: QuotaPool[]; updated_at: string }; // the plan limits the agent last reported
};

// ACP quota: an account's limits, such as a plan's 5-hour and weekly windows.
export type QuotaMeter = { meterId: string; label?: string; usedPercent?: number; window?: string; resetsAt?: string; status?: string };
export type QuotaPool = { poolId: string; label?: string; description?: string; state?: string; meters: QuotaMeter[] };

export type Mode = { id: string; name: string; description?: string };

export type QueuedMessage = { id: string; text: string; images?: string[] };
export type TextFile = { path: string; content: string; version: string }; // version of the content
export type ImageData = { mime_type: string; data: string }; // base64

export type Session = {
  id: string;
  environment: string; // its name; empty once deleted
  workspace_status: string;
  harness: string;
  title: string;
  cwd: string;
  repos?: string[]; // picked for this session, "owner/name"
  status: "starting" | "idle" | "running" | "waiting_permission" | "ended";
  provider_session_id?: string;
  modes?: { currentModeId: string; availableModes: Mode[] };
  mode_id?: string;
  config?: ConfigOption[];
  usage?: Usage;
  changes?: { files: number; additions: number; deletions: number; repo_count?: number; branch?: string; git?: RepoChanges[] }; // git: without patches and commits
  queue?: QueuedMessage[]; // not sent yet; missing in lists
  unread?: boolean; // finished since the user last looked
  step?: string; // what the agent does or asks for right now
  created_at: string;
  active_at: string; // when something last happened in the conversation
};

export type SessionEvent = {
  id: number; // 0 for live-only events
  ts: string;
  kind: string;
  payload?: any;
};

export type AuditEvent = {
  id: number;
  ts: string;
  actor_user_id: string;
  action: string;
  resource_type: string;
  resource_id: string;
  details_json?: string;
};

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public findings?: any) {
    super(message);
  }
}

const DEV_KEY = "cot.devUser";
export const devUser = {
  get: () => localStorage.getItem(DEV_KEY) ?? "",
  set: (u: string) => (u ? localStorage.setItem(DEV_KEY, u) : localStorage.removeItem(DEV_KEY)),
};

function headers(extra?: Record<string, string>): Record<string, string> {
  const h: Record<string, string> = { "X-Cot-Request": "1", ...extra };
  const d = devUser.get();
  if (d) h["X-Cot-Dev-User"] = d;
  return h;
}

export async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch("/api/v1" + path, {
    method,
    headers: headers(body !== undefined ? { "Content-Type": "application/json" } : undefined),
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) {
    throw new ApiError(res.status, data?.code ?? "error", data?.error ?? res.statusText, data?.findings);
  }
  return data as T;
}

export const get = <T,>(p: string) => api<T>("GET", p);
export const post = <T,>(p: string, b?: unknown) => api<T>("POST", p, b ?? {});
export const put = <T,>(p: string, b?: unknown) => api<T>("PUT", p, b ?? {});
export const del = <T,>(p: string) => api<T>("DELETE", p);

// Reads a session's Server-Sent Events with fetch (so dev identities work),
// after stored id `after`, reconnecting from the last one it handed over.
// The stored backlog arrives as one batch, so a long session renders once
// instead of once per network chunk. Returns a stop function.
export function streamSession(
  id: string,
  after: number,
  onEvents: (e: SessionEvent[]) => void,
  onState: (s: "connecting" | "live" | "error") => void,
): () => void {
  let stopped = false;
  let last = after;
  let ctrl: AbortController | null = null;
  const run = async () => {
    let delay = 500;
    while (!stopped) {
      ctrl = new AbortController();
      onState("connecting");
      try {
        const res = await fetch(`/api/v1/sessions/${id}/events?after=${last}`, {
          headers: headers({ Accept: "text/event-stream" }),
          signal: ctrl.signal,
        });
        if (res.status === 404) {
          onState("error");
          return;
        }
        if (!res.ok || !res.body) throw new Error(String(res.status));
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
        let buf = "";
        let ready = false;
        let batch: SessionEvent[] = [];
        const flush = () => {
          if (!batch.length) return;
          for (const e of batch) if (e.id) last = Math.max(last, e.id);
          onEvents(batch);
          batch = [];
        };
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += value;
          let i;
          while ((i = buf.indexOf("\n\n")) >= 0) {
            const block = buf.slice(0, i);
            buf = buf.slice(i + 2);
            let ev = "message";
            const data: string[] = [];
            for (const line of block.split("\n")) {
              if (line.startsWith("event:")) ev = line.slice(6).trim();
              else if (line.startsWith("data:")) data.push(line.slice(5).trimStart());
            }
            if (ev === "ready") {
              ready = true;
              flush();
              onState("live");
              delay = 500;
              continue;
            }
            if (!data.length) continue;
            batch.push(JSON.parse(data.join("\n")) as SessionEvent);
          }
          if (ready) flush();
        }
      } catch (err) {
        if (stopped) return;
      }
      if (stopped) return;
      onState("connecting");
      await new Promise((r) => setTimeout(r, delay));
      delay = Math.min(delay * 2, 5000);
    }
  };
  run();
  return () => {
    stopped = true;
    ctrl?.abort();
  };
}

export function imageURL(session: string, image: string) {
  const d = devUser.get(); // an <img> cannot send headers
  return `/api/v1/sessions/${session}/images/${image}${d ? `?dev_user=${encodeURIComponent(d)}` : ""}`;
}

// An image file in the session's sandbox, read each time it is shown.
export function sandboxImageURL(session: string, path: string) {
  const d = devUser.get();
  return `/api/v1/sessions/${session}/image?path=${encodeURIComponent(path)}${d ? `&dev_user=${encodeURIComponent(d)}` : ""}`;
}

export type TerminalKind = "sessions" | "login";

export function terminalURL(kind: TerminalKind, name: string, cols: number, rows: number, root = false) {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const q = new URLSearchParams({ w: String(cols), h: String(rows) });
  if (root) q.set("root", "true");
  const d = devUser.get();
  if (d) q.set("dev_user", d);
  const path = kind === "login" ? `auth/${encodeURIComponent(name)}/login` : `${kind}/${encodeURIComponent(name)}/terminal`;
  return `${proto}//${location.host}/api/v1/${path}?${q}`;
}
