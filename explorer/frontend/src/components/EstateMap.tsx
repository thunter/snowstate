import { useCallback, useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import type { ElementDefinition, StylesheetJson } from "cytoscape";
import cytoscape from "../lib/cy";
import { api, type StateRow } from "../api";
import { projectColor, themeColors } from "../lib/colors";
import { keysForSelection, splitKey } from "../lib/tree";
import { estateView, stateOf } from "../lib/estate";
import { GraphView, NodeInfo } from "./GraphDiff";
import type { Core } from "cytoscape";

export type EstateMode = "states" | "resources";

interface Props {
  backend: string;
  states: StateRow[];
  poll: number | false;
  mode: EstateMode;
  /** Sidebar/chip selection: a state key, a prefix, or null for all. */
  selection: string | null;
  onMode: (m: EstateMode) => void;
  onFocus: (sel: string | undefined) => void;
  onOpen: (key: string) => void;
  onVersion: (key: string, versionId: string) => void;
}

export default function EstateMap(props: Props) {
  const { states, mode, onMode } = props;
  return (
    <div>
      <div className="page-title">
        <h1>Estate map</h1>
        <div className="seg" style={{ marginLeft: 8 }}>
          <button className={mode === "states" ? "active" : ""} onClick={() => onMode("states")}>States</button>
          <button className={mode === "resources" ? "active" : ""} onClick={() => onMode("resources")}>Resources</button>
        </div>
        <span className="muted">{states.length} states</span>
      </div>
      {mode === "resources" ? <EstateResources {...props} /> : <EstateStates {...props} />}
    </div>
  );
}

/** Every state's current resource graph on one canvas, or a focused few with their neighbours. */
function EstateResources({ backend, states, poll, selection, onFocus, onOpen, onVersion }: Props) {
  const q = useQuery({ queryKey: ["estate-graph", backend], queryFn: () => api.estateGraph(backend), refetchInterval: poll });
  const projects = useMemo(() => states.map((s) => s.project), [states]);
  const focusKeys = useMemo(() => keysForSelection(states, selection), [states, selection]);
  const focus = useMemo(() => new Set(focusKeys), [focusKeys]);
  const view = useMemo(() => (q.data ? estateView(q.data, focus) : null), [q.data, focus]);
  const byKey = useMemo(() => new Map(states.map((s) => [s.state_key, s])), [states]);

  const decorate = useCallback(
    (cy: Core) => {
      for (const s of states) {
        const n = cy.getElementById(s.state_key);
        if (!n.nonempty()) continue;
        const color = projectColor(s.project, projects);
        n.style({ "border-color": color, color, "background-color": color, "background-opacity": n.isParent() ? 0.06 : 0.2 });
        if (!n.isParent()) n.addClass("neighbor");
        if (s.lock_ref) n.style({ "border-color": themeColors().lock, "border-width": 3 });
      }
    },
    [states, projects],
  );

  const card = useCallback(
    (node: Record<string, unknown>) => {
      const key = stateOf(String(node.id));
      const s = byKey.get(key);
      return (
        <NodeInfo node={node.kind === "state" ? { ...node, id: `${key}#(state)` } : node}>
          <div className="muted mono" style={{ marginTop: 6 }}>{key}{s ? ` · #${s.serial}` : ""}</div>
          <div className="actions">
            <button className="btn" onClick={() => onOpen(key)}>Open timeline</button>
            {s?.current_version_id && (
              <button className="btn" onClick={() => onVersion(key, s.current_version_id!)}>Current version</button>
            )}
            {!focus.has(key) && (
              <button className="btn" onClick={() => onFocus(key)}>Focus</button>
            )}
          </div>
        </NodeInfo>
      );
    },
    [byKey, focus, onFocus, onOpen, onVersion],
  );

  return (
    <div>
      <div className="chips">
        <span className={`chip ${focus.size ? "" : "active"}`} onClick={() => onFocus(undefined)}>All</span>
        {states.map((s) => (
          <span
            key={s.state_key}
            className={`chip ${focus.has(s.state_key) && focus.size === 1 ? "active" : ""}`}
            style={{ borderColor: projectColor(s.project, projects) }}
            onClick={() => onFocus(s.state_key)}
          >
            {s.state_key}
          </span>
        ))}
      </div>
      <p className="muted" style={{ margin: "0 0 8px" }}>
        {focus.size
          ? `Showing ${focusKeys.join(", ")}${view?.neighbors.length ? `, with the states it reads or is read by collapsed: ${view.neighbors.join(", ")}` : ""}. Double-click a collapsed state to switch to it.`
          : "Every state's current resources. Purple arrows are terraform_remote_state reads. Double-click a state to focus on it; click anything for its timeline or current version."}
      </p>
      {q.error && <div className="error">{String(q.error.message)}</div>}
      {!view ? (
        <div className="empty" style={{ minHeight: 300 }}>Loading the estate…</div>
      ) : (
        <GraphView
          key={[...focus].join("|")}
          diff={view.diff}
          frame="fit"
          tall
          decorate={decorate}
          renderCard={card}
          onNodeDoubleTap={(id) => {
            const key = stateOf(id);
            if (byKey.has(key)) onFocus(key);
          }}
          title={focus.size ? [...focus].join(", ") : "Estate"}
        />
      )}
    </div>
  );
}

/** Every state as a node, sized by resources, with the remote-state reads between them. */
function EstateStates({ backend, states, poll, onOpen }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  const q = useQuery({ queryKey: ["estate", backend], queryFn: () => api.estate(backend), refetchInterval: poll });
  const projects = useMemo(() => states.map((s) => s.project), [states]);
  const sizes = useMemo(() => new Map(states.map((s) => [s.state_key, s.resources])), [states]);

  useEffect(() => {
    if (!ref.current || !q.data) return;
    const c = themeColors();
    const known = new Set(q.data.nodes.map((n) => n.state_key));
    const els: ElementDefinition[] = [];
    const prefixes = new Set<string>();
    for (const n of q.data.nodes) {
      const { prefix, workspace } = splitKey(n.state_key);
      if (!prefixes.has(prefix)) {
        prefixes.add(prefix);
        els.push({ data: { id: `p:${prefix}`, label: prefix, color: projectColor(n.project, projects) }, classes: "prefix" });
      }
      els.push({
        data: {
          id: n.state_key,
          parent: `p:${prefix}`,
          label: `${workspace}\n#${n.serial} · ${sizes.get(n.state_key) ?? 0} res`,
          color: projectColor(n.project, projects),
          size: 34 + Math.sqrt(sizes.get(n.state_key) ?? 0) * 6,
        },
        classes: n.locked ? "locked" : "",
      });
    }
    for (const e of q.data.edges) {
      if (!e.target) continue;
      if (!known.has(e.target)) {
        known.add(e.target);
        els.push({ data: { id: e.target, label: `${e.target}\n(not in this backend)`, color: c.faint, size: 30 }, classes: "outside" });
      }
      els.push({ data: { id: `${e.source}->${e.target}`, source: e.source, target: e.target, label: `${e.reads}×`, via: e.via } });
    }

    const style: StylesheetJson = [
      {
        selector: "node",
        style: {
          label: "data(label)",
          "text-wrap": "wrap",
          "text-valign": "bottom",
          "text-margin-y": 6,
          color: c.text,
          "font-size": 10,
          "font-family": "JetBrains Mono, SF Mono, Menlo, monospace",
          width: "data(size)",
          height: "data(size)",
          "background-color": "data(color)",
          "background-opacity": 0.85,
          "border-width": 2,
          "border-color": c.bg,
        },
      },
      {
        selector: "node.prefix",
        style: {
          "text-valign": "top",
          "text-margin-y": -4,
          shape: "round-rectangle",
          "background-color": "data(color)",
          "background-opacity": 0.06,
          "border-color": "data(color)",
          "border-width": 1,
          "border-style": "dashed",
          color: "data(color)",
          "font-size": 11,
          padding: "18px",
        },
      },
      { selector: "node.locked", style: { "border-color": c.lock, "border-width": 4, "border-style": "double" } },
      { selector: "node.outside", style: { "background-opacity": 0.2, "border-style": "dashed", "border-color": c.faint } },
      {
        selector: "edge",
        style: {
          "curve-style": "bezier",
          width: 2,
          "line-color": c.restore,
          "target-arrow-color": c.restore,
          "target-arrow-shape": "triangle",
          label: "data(label)",
          "font-size": 9,
          color: c.muted,
          "text-background-color": c.bg,
          "text-background-opacity": 1,
          "text-background-padding": "2px",
        },
      },
    ] as StylesheetJson;

    const cy = cytoscape({ container: ref.current, elements: els, style, wheelSensitivity: 0.25 });
    const layout = cy.layout({
      name: "elk",
      fit: true,
      padding: 30,
      nodeDimensionsIncludeLabels: true,
      elk: { algorithm: "layered", "elk.direction": "RIGHT", "elk.hierarchyHandling": "INCLUDE_CHILDREN", "elk.spacing.nodeNode": 30, "elk.layered.spacing.nodeNodeBetweenLayers": 80 },
    } as never);
    layout.run();
    cy.on("tap", "node", (ev) => {
      const id = ev.target.id();
      if (!id.startsWith("p:") && states.some((s) => s.state_key === id)) onOpen(id);
    });
    return () => {
      layout.stop();
      cy.destroy();
    };
  }, [q.data, projects, sizes, states, onOpen]);

  return (
    <div>
      <p className="muted" style={{ marginTop: 4 }}>
        {q.data?.edges.length ?? 0} remote-state reads.
        Arrows point from a state to the state it reads with <span className="mono">terraform_remote_state</span>. Node
        size is resource count; a double orange ring means the state is locked. Click a state to open its timeline.
      </p>
      {q.error && <div className="error">{String(q.error.message)}</div>}
      <div className="graph-wrap tall">
        <div className="graph-canvas" ref={ref} />
      </div>
    </div>
  );
}
