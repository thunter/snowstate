import { useCallback, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type StateRow } from "../api";
import { keysForSelection } from "../lib/tree";
import { isMainRef, relativeTime, shortRef, shortSha } from "../lib/timeline";
import Timeline from "./Timeline";
import { LockBadge } from "./WorkspaceTree";

interface Props {
  backend: string;
  states: StateRow[];
  selection: string | null;
  selectedVersion: string | null;
  poll: number | false;
  onVersion: (id: string) => void;
}

export default function TimelineView({ backend, states, selection, selectedVersion, poll, onVersion }: Props) {
  const keys = useMemo(() => keysForSelection(states, selection), [states, selection]);
  const [showAudit, setShowAudit] = useState(true);
  const q = useQuery({
    queryKey: ["timeline", backend, keys],
    queryFn: () => api.timeline(backend, keys),
    enabled: keys.length > 0,
    refetchInterval: poll,
    placeholderData: (prev) => prev,
  });
  const onSelect = useCallback((id: string) => onVersion(id), [onVersion]);

  if (!selection || !keys.length) {
    return (
      <div className="empty">
        <div>
          <h2>Pick a workspace</h2>
          <p>Choose a state on the left, or a prefix to compare all its workspaces side by side.</p>
        </div>
      </div>
    );
  }

  const selStates = states.filter((s) => keys.includes(s.state_key));
  const versions = q.data?.versions ?? [];
  const contributors = new Set(versions.map((v) => v.created_by)).size;
  const branchApplies = versions.filter((v) => v.git_ref && !isMainRef(v.git_ref)).length;
  const recent = [...versions].sort((a, b) => b.created_at.localeCompare(a.created_at)).slice(0, 25);

  return (
    <div>
      <div className="page-title">
        <h1>{selection}</h1>
        {keys.length > 1 && <span className="muted">{keys.length} workspaces</span>}
        {selStates.some((s) => s.lock_ref) && <LockBadge since={selStates.find((s) => s.lock_ref)!.lock_acquired_at} />}
      </div>
      <div className="muted">
        Last change {selStates.length ? relativeTime(selStates.map((s) => s.updated_at).sort().at(-1)!) : "—"}
      </div>

      <div className="stats">
        <Stat k="Versions" v={versions.length} />
        <Stat k="Resources now" v={selStates.reduce((n, s) => n + s.resources, 0)} />
        <Stat k="Contributors" v={contributors} />
        <Stat k="Branch applies" v={branchApplies} />
        <Stat k="Restores" v={versions.filter((v) => v.restored_from).length} />
      </div>

      <div className="card">
        <div className="card-head">
          <h3>Timeline</h3>
          <div className="legend">
            <span><i style={{ background: "var(--accent)" }} /> CI apply</span>
            <span><i style={{ border: "2px solid var(--accent)" }} /> branch apply</span>
            <span><i style={{ background: "var(--changed)" }} /> local apply</span>
            <span><i style={{ background: "var(--restore)" }} /> restore</span>
            <span><i style={{ background: "var(--added)" }} /> first version</span>
            <span><i style={{ background: "var(--lock)" }} /> lock held</span>
          </div>
          <div style={{ flex: 1 }} />
          <span className="muted">scroll to zoom · drag to pan</span>
          <button className={`btn ${showAudit ? "active" : ""}`} onClick={() => setShowAudit(!showAudit)}>
            Audit events
          </button>
        </div>
        {q.error ? (
          <div className="error">{String(q.error.message)}</div>
        ) : !q.data ? (
          <div className="empty" style={{ minHeight: 160 }}>Loading…</div>
        ) : (
          <Timeline keys={keys} data={q.data} selected={selectedVersion} showAudit={showAudit} onSelect={onSelect} />
        )}
      </div>

      <div className="card activity">
        <div className="card-head">
          <h3>Recent applies</h3>
        </div>
        <table>
          <thead>
            <tr>
              <th>When</th>
              <th>State</th>
              <th>Serial</th>
              <th>Who</th>
              <th>Ref</th>
              <th>Commit</th>
              <th>Change</th>
            </tr>
          </thead>
          <tbody>
            {recent.map((v) => (
              <tr key={v.version_id} onClick={() => onVersion(v.version_id)}>
                <td className="muted">{relativeTime(v.created_at)}</td>
                <td className="mono">{v.state_key}</td>
                <td className="mono">#{v.serial}</td>
                <td>{v.created_by}</td>
                <td>
                  {v.restored_from ? (
                    <span className="chip restore">restore</span>
                  ) : v.git_ref ? (
                    <span className={`chip ${isMainRef(v.git_ref) ? "main" : "branch"}`}>{shortRef(v.git_ref)}</span>
                  ) : (
                    <span className="chip warn">local</span>
                  )}
                </td>
                <td className="mono muted">{shortSha(v.commit_sha) ?? "—"}</td>
                <td className="delta">
                  {v.changes ? (
                    <>
                      <span className="a">+{v.changes.added}</span> <span className="r">−{v.changes.removed}</span>{" "}
                      <span className="c">~{v.changes.changed}</span>
                    </>
                  ) : (
                    <span className="muted">no inventory</span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function Stat({ k, v }: { k: string; v: number | string }) {
  return (
    <div className="stat">
      <div className="v">{v}</div>
      <div className="k">{k}</div>
    </div>
  );
}
