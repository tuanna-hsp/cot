// A row of the session's details: an icon, then what it is or does.
export const rowCls = "flex min-h-8 w-full items-center gap-2.5 rounded-control px-2 text-left text-body transition-colors duration-150 enabled:hover:bg-fill [a&]:hover:bg-fill disabled:opacity-60";

const icon = { className: "size-4 shrink-0 text-ink-soft", viewBox: "0 0 16 16", fill: "none", stroke: "currentColor", strokeWidth: 1.3, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": true } as const;

export function AgentIcon() {
  return <svg {...icon}><rect x="2.5" y="5" width="11" height="8" rx="2" /><path d="M8 5V2.5M6 8.5v1M10 8.5v1" /></svg>;
}

export function BoxIcon() {
  return <svg {...icon}><path d="M8 1.8 13.5 4.8v6.4L8 14.2 2.5 11.2V4.8z" /><path d="M2.5 4.8 8 7.8l5.5-3M8 7.8v6.4" /></svg>;
}

export function RepoIcon() {
  return <svg {...icon}><path d="M2 4.5a1 1 0 0 1 1-1h3l1.5 1.5H13a1 1 0 0 1 1 1V12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z" /></svg>;
}

export function BranchIcon({ className }: { className?: string }) {
  return <svg {...icon} className={className ?? icon.className}><circle cx="4.5" cy="3.5" r="1.5" /><circle cx="4.5" cy="12.5" r="1.5" /><circle cx="11.5" cy="5" r="1.5" /><path d="M4.5 5v6M11.5 6.5c0 2.5-3 2.5-5 3.2-1.2.4-2 .8-2 1.3" /></svg>;
}

export function GitIcon() {
  return <svg {...icon}><circle cx="8" cy="8" r="2.5" /><path d="M1.5 8h4M10.5 8h4" /></svg>;
}

export function DiffIcon() {
  return <svg {...icon}><path d="M4.5 2.5h5l3 3v8h-8z" /><path d="M6.5 7h3M8 5.5v3M6.5 11h3" /></svg>;
}
