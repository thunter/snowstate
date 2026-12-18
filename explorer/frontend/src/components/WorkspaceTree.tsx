import { useMemo, useState } from "react";
import type { StateRow } from "../api";
import { buildTree, splitKey } from "../lib/tree";
import { projectColor } from "../lib/colors";
import { humanDuration, relativeTime } from "../lib/timeline";

interface Props {
  states: StateRow[];
  loading: boolean;
  selection: string | null;
  onSelect: (sel: string) => void;
}

export function LockBadge({ since }: { since: string | null }) {
  return (
    <span className="lock-badge" title="Locked">
      <span className="dot" />
      {since ? humanDuration(Date.now() - new Date(since).getTime()) : "locked"}
    </span>
  );
}

export default function WorkspaceTree({ states, loading, selection, onSelect }: Props) {
  const [filter, setFilter] = useState("");
  const tree = useMemo(() => buildTree(states, filter), [states, filter]);
  const projects = useMemo(() => states.map((s) => s.project), [states]);

  return (
    <div>
      <input
        className="search"
        placeholder="Filter states…"
        value={filter}
        onChange={(e) => setFilter(e.target.value)}
      />
      {loading && <div className="muted">Loading states…</div>}
      {!loading && !tree.length && <div className="muted">No states match.</div>}
      {tree.map((p) => (
        <div key={p.project}>
          <div className="tree-project">
            <span className="swatch" style={{ background: projectColor(p.project, projects) }} />
            {p.project}
          </div>
          {p.prefixes.map((px) => {
            const locked = px.workspaces.some((w) => w.lock_ref);
            return (
              <div key={px.prefix}>
                <div
                  className={`tree-row ${selection === px.prefix ? "selected" : ""}`}
                  onClick={() => onSelect(px.prefix)}
                  title={`All workspaces of ${px.prefix}`}
                >
                  <span className="name tree-prefix">{px.label}</span>
                  {locked && <span className="lock-badge"><span className="dot" /></span>}
                  <span className="muted">{px.workspaces.length}</span>
                </div>
                {px.workspaces.map((w) => (
                  <div
                    key={w.state_key}
                    className={`tree-row tree-ws ${selection === w.state_key ? "selected" : ""}`}
                    onClick={() => onSelect(w.state_key)}
                    title={w.state_key}
                  >
                    <span className="name">{splitKey(w.state_key).workspace}</span>
                    {w.lock_ref ? (
                      <LockBadge since={w.lock_acquired_at} />
                    ) : (
                      <span className="meta">
                        #{w.serial} · {relativeTime(w.updated_at)}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            );
          })}
        </div>
      ))}
    </div>
  );
}
