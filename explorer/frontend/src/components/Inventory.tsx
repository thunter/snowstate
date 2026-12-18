import { useDeferredValue, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api";
import { displayName } from "../lib/graph";

interface Props {
  backend: string;
  onOpen: (key: string) => void;
}

export default function Inventory({ backend, onOpen }: Props) {
  const [q, setQ] = useState("");
  const deferred = useDeferredValue(q);
  const res = useQuery({
    queryKey: ["inventory", backend, deferred],
    queryFn: () => api.inventory(backend, deferred),
    placeholderData: (prev) => prev,
  });
  const rows = res.data?.rows ?? [];

  return (
    <div className="inv">
      <div className="page-title">
        <h1>Inventory</h1>
        <span className="muted">{rows.length === 500 ? "first 500" : rows.length} objects deployed now</span>
      </div>
      <input
        className="search"
        style={{ maxWidth: 480, margin: "12px 0" }}
        placeholder="Search address, type, state or name…"
        value={q}
        onChange={(e) => setQ(e.target.value)}
        autoFocus
      />
      {res.error && <div className="error">{String(res.error.message)}</div>}
      <div className="card">
        <table>
          <thead>
            <tr>
              <th>State</th>
              <th>Address</th>
              <th>Type</th>
              <th>Name</th>
              <th>Provider</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={`${r.state_key}#${r.address}#${r.deposed ?? ""}`} onClick={() => onOpen(r.state_key)}>
                <td className="mono">{r.state_key}</td>
                <td className="mono">
                  {r.address}
                  {r.deposed && <span className="chip warn" style={{ marginLeft: 6 }}>deposed</span>}
                  {r.status === "tainted" && <span className="chip warn" style={{ marginLeft: 6 }}>tainted</span>}
                </td>
                <td className="mono">{r.mode === "data" ? `data.${r.resource_type}` : r.resource_type}</td>
                <td className="attr">{displayName(r) ?? ""}</td>
                <td className="attr">{r.provider?.replace(/^registry\.terraform\.io\//, "")}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
