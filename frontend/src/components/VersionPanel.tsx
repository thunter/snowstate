import { useQuery } from "@tanstack/react-query";
import { api, type GraphNode } from "../api";
import { commitUrl, isMainRef, shortRef, shortSha } from "../lib/timeline";
import GraphDiff from "./GraphDiff";

interface Props {
  backend: string;
  versionId: string;
  compareId: string | null;
  onCompare: (id: string | undefined) => void;
  onNavigate: (id: string) => void;
  onClose: () => void;
}

export default function VersionPanel({ backend, versionId, compareId, onCompare, onNavigate, onClose }: Props) {
  const vq = useQuery({ queryKey: ["version", backend, versionId], queryFn: () => api.version(backend, versionId) });
  const v = vq.data;
  // Compare against the chosen version, else the previous one (or nothing, for a first version).
  const base = compareId ?? v?.previous_version_id ?? null;
  const dq = useQuery({
    queryKey: ["diff", backend, base, versionId],
    queryFn: () => api.diff(backend, versionId, base),
    enabled: !!v,
  });
  // Versions of the same state, for the compare picker.
  const tq = useQuery({
    queryKey: ["timeline", backend, [v?.state_key]],
    queryFn: () => api.timeline(backend, [v!.state_key]),
    enabled: !!v,
  });

  const changes = (dq.data?.nodes ?? []).filter(
    (n) => (n.kind === "resource" || n.kind === "data source") && n.status && n.status !== "unchanged",
  );
  const sym = { added: "+", removed: "−", changed: "~", unchanged: " " } as const;
  const commit = commitUrl(v?.repository_url ?? null, v?.commit_sha ?? null);

  return (
    <aside className="drawer">
      <div className="drawer-head">
        <div style={{ flex: 1, minWidth: 0 }}>
          <h2>
            {v ? `${v.state_key} #${v.serial}` : "Loading…"}{" "}
            {v?.is_current && <span className="chip main">current</span>}
          </h2>
          {v && <div className="muted">{new Date(v.created_at).toLocaleString()} · {v.created_by}</div>}
        </div>
        <button className="btn" disabled={!v?.previous_version_id} onClick={() => v?.previous_version_id && onNavigate(v.previous_version_id)} title="Previous version">
          ←
        </button>
        <button className="btn" disabled={!v?.next_version_id} onClick={() => v?.next_version_id && onNavigate(v.next_version_id)} title="Next version">
          →
        </button>
        <button className="btn" onClick={onClose} title="Close">
          ✕
        </button>
      </div>
      <div className="drawer-body">
        {vq.error && <div className="error">{String(vq.error.message)}</div>}
        {v && (
          <>
            {v.uncommitted_changes && (
              <div className="warning">Applied with uncommitted changes in the working tree: the commit doesn't fully describe this version.</div>
            )}
            {!v.provenance_source && <div className="warning">No provenance recorded: applied outside snowstate's sidecar or before provenance existed.</div>}
            <dl className="kv">
              <dt>Source</dt>
              <dd>
                {v.restored_from ? (
                  <span className="chip restore">restored from {v.restored_from.slice(0, 8)}</span>
                ) : (
                  v.provenance_source ?? "—"
                )}
              </dd>
              <dt>Ref</dt>
              <dd>{v.git_ref ? <span className={`chip ${isMainRef(v.git_ref) ? "main" : "branch"}`}>{shortRef(v.git_ref)}</span> : "—"}</dd>
              <dt>Commit</dt>
              <dd className="mono">{commit ? <a href={commit} target="_blank" rel="noreferrer">{shortSha(v.commit_sha)}</a> : shortSha(v.commit_sha) ?? "—"}</dd>
              <dt>Repository</dt>
              <dd className="mono">{v.repository_url ?? "—"}</dd>
              <dt>CI run</dt>
              <dd>{v.run_url ? <a href={v.run_url} target="_blank" rel="noreferrer">{v.run_url.replace(/^https:\/\/[^/]+\//, "")}</a> : "—"}</dd>
              {v.module_path && (
                <>
                  <dt>Module path</dt>
                  <dd className="mono">{v.module_path}</dd>
                </>
              )}
              <dt>Outputs</dt>
              <dd className="mono">{v.outputs.length ? v.outputs.map((o) => o.name).join(", ") : "—"}</dd>
            </dl>

            <div className="card">
              <div className="card-head">
                <h3>Structural changes</h3>
                <span className="muted">vs</span>
                <select
                  className="btn"
                  value={compareId ?? ""}
                  onChange={(e) => onCompare(e.target.value || undefined)}
                >
                  <option value="">{v.previous_version_id ? "previous version" : "nothing (first version)"}</option>
                  {(tq.data?.versions ?? [])
                    .filter((o) => o.version_id !== v.version_id)
                    .reverse()
                    .map((o) => (
                      <option key={o.version_id} value={o.version_id}>
                        #{o.serial} · {new Date(o.created_at).toLocaleDateString()} · {o.created_by}
                      </option>
                    ))}
                </select>
                <div style={{ flex: 1 }} />
                {dq.data && (
                  <span className="delta">
                    <span className="a">+{dq.data.summary.resources.added}</span>{" "}
                    <span className="r">−{dq.data.summary.resources.removed}</span>{" "}
                    <span className="c">~{dq.data.summary.resources.changed}</span>
                  </span>
                )}
              </div>
              <div style={{ padding: "8px 14px" }}>
                <div className="muted" style={{ fontSize: 11, marginBottom: 6 }}>
                  Resources added, removed, or whose identifying attributes or instances changed. snowstate doesn't keep
                  attribute values, so this isn't a full plan diff.
                </div>
                {dq.isLoading && <div className="muted">Computing…</div>}
                {dq.data && !changes.length && <div className="muted">No structural change.</div>}
                <div className="changes-list">
                  {changes.map((n: GraphNode) => (
                    <div key={n.id} style={{ color: `var(--${n.status})` }}>
                      <span className="sym">{sym[n.status!]}</span>
                      <span>{n.id.split("#").slice(1).join("#")}</span>
                    </div>
                  ))}
                </div>
              </div>
            </div>

            {dq.data && <GraphDiff key={`${base}-${versionId}`} diff={dq.data} />}
          </>
        )}
      </div>
    </aside>
  );
}
