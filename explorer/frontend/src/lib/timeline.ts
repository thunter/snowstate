// Pure helpers for the swimlane timeline, kept apart from D3 rendering so
// they can be unit-tested.
import type { AuditEvent, Version } from "../api";

export type VersionKind = "apply" | "restore" | "first" | "local";

export function versionKind(v: Version, isFirst: boolean): VersionKind {
  if (v.restored_from) return "restore";
  if (isFirst) return "first";
  if (v.provenance_source !== "github-actions") return "local";
  return "apply";
}

/** Dot radius grows with how much a version changed, on a sqrt scale, clamped. */
export function changeRadius(v: Version, min = 5, max = 16): number {
  const c = v.changes;
  if (!c) return min;
  const n = c.added + c.removed + c.changed;
  if (n === 0) return min;
  return Math.min(max, min + Math.sqrt(n) * 2.2);
}

export function shortRef(ref: string | null): string | null {
  if (!ref) return null;
  return ref.replace(/^refs\/heads\//, "").replace(/^refs\/tags\//, "tag:");
}

export function isMainRef(ref: string | null): boolean {
  const r = shortRef(ref);
  return r === "main" || r === "master";
}

export function shortSha(sha: string | null): string | null {
  return sha ? sha.slice(0, 7) : null;
}

/** https://github.com/o/r + sha -> commit URL; other hosts get null rather than a guess. */
export function commitUrl(repo: string | null, sha: string | null): string | null {
  if (!repo || !sha || !/^https:\/\/(github\.com|gitlab\.com)\//.test(repo)) return null;
  return repo.startsWith("https://gitlab.com/") ? `${repo}/-/commit/${sha}` : `${repo}/commit/${sha}`;
}

/** Audit markers: locks that never saw a write are interesting; routine ones are not. */
export interface Marker {
  time: Date;
  state_key: string;
  kind: "lock" | "force-unlock" | "restore" | "failed" | "abandoned";
  event: AuditEvent;
}

export function auditMarkers(events: AuditEvent[], openLockRefs: Set<string>): Marker[] {
  // lock_ref -> whether a version was written under it
  const wrote = new Set<string>();
  for (const e of events) if (e.action === "PUT" && e.lock_ref && e.result === "OK") wrote.add(e.lock_ref);
  const out: Marker[] = [];
  for (const e of events) {
    const base = { time: new Date(e.event_time), state_key: e.state_key, event: e };
    if (e.result !== "OK") out.push({ ...base, kind: "failed" });
    else if (e.action === "FORCE_UNLOCK") out.push({ ...base, kind: "force-unlock" });
    else if (e.action === "LOCK" && e.lock_ref && openLockRefs.has(e.lock_ref)) out.push({ ...base, kind: "abandoned" });
    else if (e.action === "LOCK" && e.lock_ref && !wrote.has(e.lock_ref)) out.push({ ...base, kind: "lock" });
  }
  return out;
}

export function humanDuration(ms: number): string {
  const m = Math.round(ms / 60000);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h ${m % 60}m`;
  return `${Math.floor(h / 24)}d`;
}

export function relativeTime(iso: string, now = Date.now()): string {
  const d = now - new Date(iso).getTime();
  if (d < 60_000) return "just now";
  return `${humanDuration(d)} ago`;
}
