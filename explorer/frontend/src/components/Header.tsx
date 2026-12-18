import { useQuery } from "@tanstack/react-query";
import { api, type BackendInfo } from "../api";
import type { View } from "../App";

interface Props {
  backends: BackendInfo[];
  backend: string | undefined;
  onBackend: (id: string) => void;
  view: View;
  onView: (v: View) => void;
  theme: string;
  onTheme: () => void;
}

const VIEWS: { id: View; label: string }[] = [
  { id: "timeline", label: "Timeline" },
  { id: "estate", label: "Estate map" },
  { id: "inventory", label: "Inventory" },
];

export default function Header({ backends, backend, onBackend, view, onView, theme, onTheme }: Props) {
  const who = useQuery({ queryKey: ["whoami"], queryFn: api.whoami, staleTime: Infinity });
  return (
    <header className="header">
      <div className="brand">
        <span className="logo">❄</span> Snowstate Explorer
      </div>
      <nav className="tabs">
        {VIEWS.map((v) => (
          <button key={v.id} className={`tab ${view === v.id ? "active" : ""}`} onClick={() => onView(v.id)}>
            {v.label}
          </button>
        ))}
      </nav>
      <div className="spacer" />
      <label className="picker">
        <span className="muted">Backend</span>
        <select value={backend ?? ""} onChange={(e) => onBackend(e.target.value)}>
          {backends.map((b) => (
            <option key={b.id} value={b.id}>
              {b.id}
              {b.ready ? "" : "  (needs migration 0003)"}
            </option>
          ))}
        </select>
      </label>
      {who.data && (
        <span className="whoami" title={`account ${who.data.account}`}>
          {who.data.role}
        </span>
      )}
      <button className="btn" onClick={onTheme} title="Toggle theme">
        {theme === "dark" ? "☀" : "☾"}
      </button>
    </header>
  );
}
