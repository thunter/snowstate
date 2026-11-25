import { useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import type { ElementDefinition, StylesheetJson } from "cytoscape";
import cytoscape from "../lib/cy";
import { api, type StateRow } from "../api";
import { projectColor, themeColors } from "../lib/colors";
import { splitKey } from "../lib/tree";

interface Props {
  backend: string;
  states: StateRow[];
  poll: number | false;
  onOpen: (key: string) => void;
}

/** Every state as a node, sized by resources, with the remote-state reads between them. */
export default function EstateMap({ backend, states, poll, onOpen }: Props) {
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
      <div className="page-title">
        <h1>Estate map</h1>
        <span className="muted">
          {states.length} states · {q.data?.edges.length ?? 0} remote-state reads
        </span>
      </div>
      <p className="muted" style={{ marginTop: 4 }}>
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
