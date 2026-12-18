import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import { usePolling, useHashState } from "./lib/hooks";
import WorkspaceTree from "./components/WorkspaceTree";
import TimelineView from "./components/TimelineView";
import VersionPanel from "./components/VersionPanel";
import EstateMap, { type EstateMode } from "./components/EstateMap";
import Inventory from "./components/Inventory";
import Header from "./components/Header";

export type View = "timeline" | "estate" | "inventory";

export default function App() {
  const [hash, setHash] = useHashState();
  const [theme, setTheme] = useState<string>(() => localStorage.getItem("theme") ?? "dark");
  const poll = usePolling();

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("theme", theme);
  }, [theme]);

  const backendsQ = useQuery({ queryKey: ["backends"], queryFn: api.backends });
  const backend = hash.b ?? backendsQ.data?.default ?? undefined;
  const view = (hash.view as View) ?? "timeline";

  const statesQ = useQuery({
    queryKey: ["states", backend],
    queryFn: () => api.states(backend!),
    enabled: !!backend && !!backendsQ.data?.backends.find((b) => b.id === backend)?.ready,
    refetchInterval: poll,
  });
  const states = useMemo(() => statesQ.data?.states ?? [], [statesQ.data]);

  // First visit: open the most recently changed prefix so there's something to look at.
  useEffect(() => {
    if (!hash.sel && states.length && view === "timeline") {
      const latest = [...states].sort((a, b) => b.updated_at.localeCompare(a.updated_at))[0];
      setHash({ sel: latest.state_key.slice(0, latest.state_key.lastIndexOf("/")) || latest.state_key }, true);
    }
  }, [hash.sel, states, setHash, view]);

  const ready = backendsQ.data?.backends.find((b) => b.id === backend)?.ready;

  return (
    <div className="app">
      <Header
        backends={backendsQ.data?.backends ?? []}
        backend={backend}
        onBackend={(b) => setHash({ b, sel: undefined, v: undefined, cmp: undefined })}
        view={view}
        onView={(v) => setHash({ view: v })}
        theme={theme}
        onTheme={() => setTheme(theme === "dark" ? "light" : "dark")}
      />
      <aside className="sidebar">
        <WorkspaceTree
          states={states}
          loading={statesQ.isLoading}
          selection={hash.sel ?? null}
          onSelect={(sel) => setHash({ sel, v: undefined, cmp: undefined, view: view === "inventory" ? "timeline" : view })}
        />
      </aside>
      <main className="main">
        {backendsQ.isLoading ? (
          <div className="empty">Connecting to Snowflake…</div>
        ) : backendsQ.error ? (
          <div className="error">Couldn't list backends: {String(backendsQ.error.message)}</div>
        ) : !backend ? (
          <div className="empty">
            <div>
              <h2>No snowstate backends visible</h2>
              <p>{backendsQ.data?.hint ?? "Grant this role an Install's reader role, <DB>_READER, to see its backend here."}</p>
            </div>
          </div>
        ) : ready === false ? (
          <div className="empty">
            <div>
              <h2>{backend} needs an upgrade</h2>
              <p>
                This role can't read the views Explorer needs. Either the backend predates them (run{" "}
                <span className="mono">snowstate migrate</span> for migration 0003), or the role lacks the Install's
                reader role, <span className="mono">&lt;DB&gt;_READER</span>.
              </p>
            </div>
          </div>
        ) : view === "estate" ? (
          <EstateMap
            backend={backend}
            states={states}
            poll={poll}
            mode={(hash.emode as EstateMode) ?? "states"}
            selection={hash.emode === "resources" ? hash.sel ?? null : null}
            onMode={(m) => setHash({ emode: m === "states" ? undefined : m, sel: m === "resources" ? undefined : hash.sel })}
            onFocus={(sel) => setHash({ sel })}
            onOpen={(key) => setHash({ sel: key, view: "timeline", emode: undefined })}
            onVersion={(key, v) => setHash({ sel: key, view: "timeline", emode: undefined, v, cmp: undefined })}
          />
        ) : view === "inventory" ? (
          <Inventory backend={backend} onOpen={(key) => setHash({ sel: key, view: "timeline" })} />
        ) : (
          <TimelineView
            backend={backend}
            states={states}
            selection={hash.sel ?? null}
            selectedVersion={hash.v ?? null}
            poll={poll}
            onVersion={(v) => setHash({ v, cmp: undefined })}
          />
        )}
      </main>
      {backend && hash.v && view === "timeline" && (
        <VersionPanel
          backend={backend}
          versionId={hash.v}
          compareId={hash.cmp ?? null}
          onCompare={(cmp) => setHash({ cmp })}
          onNavigate={(v) => setHash({ v, cmp: undefined })}
          onClose={() => setHash({ v: undefined, cmp: undefined })}
        />
      )}
    </div>
  );
}
