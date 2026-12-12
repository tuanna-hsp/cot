import { useSyncExternalStore } from "react";

// Edits that are not saved yet, by session and path. They survive looking at
// something else in Cot; before the page goes away the browser asks.
export type Edit = { text: string; version: string }; // version: what it is based on

let edits: ReadonlyMap<string, Edit> = new Map();
const listeners = new Set<() => void>();
const ask = (e: BeforeUnloadEvent) => e.preventDefault();

export const editKey = (session: string, path: string) => `${session}:${path}`;

export function setEdit(key: string, edit: Edit | null) {
  const next = new Map(edits);
  if (edit) next.set(key, edit);
  else next.delete(key);
  if (next.size && !edits.size) window.addEventListener("beforeunload", ask);
  if (!next.size) window.removeEventListener("beforeunload", ask);
  edits = next;
  listeners.forEach((f) => f());
}

export const getEdit = (key: string) => edits.get(key);

export function useEdits() {
  return useSyncExternalStore((f) => { listeners.add(f); return () => listeners.delete(f); }, () => edits);
}

// path is absolute; label is how it is shown.
export type FileEntry = { path: string; label: string };
export type Folder = { name: string; key: string; folders: Folder[]; files: FileEntry[] };

// The server lists files relative to the working directory, and those of other
// repositories with their full path. With several, each shows its folder.
export function fileEntries(list: string[], cwd: string): FileEntry[] {
  const several = list.some((f) => f.startsWith("/"));
  return list.map((f) => {
    const path = f.startsWith("/") ? f : `${cwd}/${f}`;
    return { path, label: several ? path.replace(/^\/home\/dev\//, "") : f };
  });
}

export function fileTree(entries: FileEntry[]): Folder {
  const root: Folder = { name: "", key: "", folders: [], files: [] };
  const known = new Map([["", root]]);
  const folder = (key: string): Folder => {
    const have = known.get(key);
    if (have) return have;
    const cut = key.lastIndexOf("/");
    const f = { name: key.slice(cut + 1), key, folders: [], files: [] };
    known.set(key, f);
    folder(cut < 0 ? "" : key.slice(0, cut)).folders.push(f);
    return f;
  };
  for (const e of entries) folder(e.label.slice(0, Math.max(0, e.label.lastIndexOf("/")))).files.push(e);
  for (const f of known.values()) {
    f.folders.sort((a, b) => a.name.localeCompare(b.name));
    f.files.sort((a, b) => a.label.localeCompare(b.label));
  }
  return root;
}

// All folders a file is in.
export const foldersOf = (label: string) => label.split("/").slice(0, -1).map((_, i, l) => l.slice(0, i + 1).join("/"));
