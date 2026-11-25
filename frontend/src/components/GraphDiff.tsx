import { useEffect, useMemo, useRef, useState } from "react";
import type { Core, StylesheetJson } from "cytoscape";
import cytoscape from "../lib/cy";
import type { Diff } from "../api";
import { toElements } from "../lib/graph";
import { themeColors } from "../lib/colors";

interface Props {
  diff: Diff;
  tall?: boolean;
}

function stylesheet(): StylesheetJson {
  const c = themeColors();
  const statusColor = { added: c.added, removed: c.removed, changed: c.changed };
  return [
    {
      selector: "node",
      style: {
        label: "data(label)",
        color: c.text,
        "font-family": "JetBrains Mono, SF Mono, Menlo, monospace",
        "font-size": 10,
        "text-valign": "center",
        "text-halign": "center",
        "background-color": c.panel2,
        "border-width": 1,
        "border-color": c.borderStrong,
        shape: "round-rectangle",
        width: "label",
        height: 22,
        padding: "6px",
      },
    },
    {
      selector: ":parent",
      style: {
        "text-valign": "top",
        "text-halign": "center",
        "background-opacity": 0.35,
        "font-size": 10,
        color: c.muted,
        padding: "12px",
      },
    },
    { selector: "node.state", style: { "border-color": c.accent, "border-width": 1.5, "font-size": 11, color: c.accent, "background-opacity": 0.12 } },
    { selector: "node.module", style: { "border-style": "dashed", "background-opacity": 0.18 } },
    { selector: "node.data-source", style: { shape: "barrel", "border-style": "dotted" } },
    { selector: "node.output", style: { shape: "tag", "background-color": c.panel, color: c.muted, "font-size": 9 } },
    { selector: "node.missing, node.external", style: { "border-style": "dashed", color: c.muted, "background-opacity": 0.2 } },
    { selector: "node.external", style: { shape: "hexagon", "border-color": c.restore, color: c.restore, height: 30 } },
    { selector: "node.instance", style: { shape: "ellipse", height: 18, "font-size": 9 } },
    ...(["added", "removed", "changed"] as const).map((s) => ({
      selector: `node.${s}`,
      style: {
        "border-color": statusColor[s],
        "border-width": 2,
        color: statusColor[s],
        "background-color": statusColor[s],
        "background-opacity": 0.14,
      },
    })),
    { selector: "node.removed", style: { "border-style": "dashed", opacity: 0.85 } },
    {
      selector: "edge",
      style: {
        width: 1.2,
        "line-color": c.borderStrong,
        "target-arrow-color": c.borderStrong,
        "target-arrow-shape": "triangle",
        "arrow-scale": 0.7,
        "curve-style": "bezier",
        opacity: 0.8,
      },
    },
    { selector: "edge.reads-state", style: { "line-color": c.restore, "target-arrow-color": c.restore, "line-style": "dashed", width: 1.6 } },
    { selector: "edge.dangling", style: { "line-style": "dotted" } },
    { selector: "edge.added", style: { "line-color": c.added, "target-arrow-color": c.added, width: 2 } },
    { selector: "edge.removed", style: { "line-color": c.removed, "target-arrow-color": c.removed, "line-style": "dashed", width: 2 } },
    { selector: ".faded", style: { opacity: 0.15 } },
    { selector: "node:selected", style: { "border-color": c.text, "border-width": 2.5 } },
  ] as StylesheetJson;
}

export default function GraphDiff({ diff, tall }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  const cyRef = useRef<Core | null>(null);
  const [focus, setFocus] = useState(() => diff.summary.resources.unchanged > 40);
  const [outputs, setOutputs] = useState(false);
  const [instances, setInstances] = useState(false);
  const [picked, setPicked] = useState<Record<string, unknown> | null>(null);
  const elements = useMemo(
    () => toElements(diff, { focusChanges: focus, showOutputs: outputs, showInstances: instances }),
    [diff, focus, outputs, instances],
  );

  useEffect(() => {
    if (!ref.current) return;
    const cy = cytoscape({
      container: ref.current,
      elements,
      style: stylesheet(),
      wheelSensitivity: 0.25,
      minZoom: 0.1,
      maxZoom: 3,
    });
    cyRef.current = cy;
    const layout = cy.layout({
      name: "elk",
      nodeDimensionsIncludeLabels: true,
      fit: false,
      padding: 20,
      elk: {
        algorithm: "layered",
        "elk.direction": "RIGHT",
        "elk.hierarchyHandling": "INCLUDE_CHILDREN",
        "elk.layered.spacing.nodeNodeBetweenLayers": 40,
        "elk.spacing.nodeNode": 14,
      },
    } as never);
    // Frame what changed; never zoom out past the point labels stay legible.
    layout.one("layoutstop", () => {
      const changed = cy.nodes(".added, .removed, .changed").filter((n) => !n.isParent());
      cy.fit(changed.length ? changed.closedNeighborhood() : undefined, 30);
      if (cy.zoom() < 0.55) {
        const target = changed.length ? changed : cy.nodes();
        cy.zoom(0.55);
        cy.center(target);
      }
    });
    layout.run();

    cy.on("tap", "node", (ev) => {
      const n = ev.target;
      const hood = n.closedNeighborhood().union(n.ancestors()).union(n.descendants());
      cy.elements().addClass("faded");
      hood.removeClass("faded");
      hood.ancestors().removeClass("faded");
      const src = diff.nodes.find((d) => d.id === n.id());
      setPicked(src ? { ...src } : { id: n.id(), label: n.data("label"), kind: n.data("kind") });
    });
    cy.on("tap", (ev) => {
      if (ev.target === cy) {
        cy.elements().removeClass("faded");
        setPicked(null);
      }
    });
    return () => {
      layout.stop();
      cy.destroy();
    };
  }, [elements, diff.nodes]);

  return (
    <div>
      <div className="graph-toolbar" style={{ marginBottom: 8 }}>
        <button className={`btn ${focus ? "active" : ""}`} onClick={() => setFocus(!focus)} title="Show only what changed, with context">
          Changes only
        </button>
        <button className={`btn ${instances ? "active" : ""}`} onClick={() => setInstances(!instances)} title="Show each for_each / count instance">
          Instances
        </button>
        <button className={`btn ${outputs ? "active" : ""}`} onClick={() => setOutputs(!outputs)}>
          Outputs
        </button>
        <button className="btn" onClick={() => cyRef.current?.fit(undefined, 20)}>
          Fit
        </button>
        <div style={{ flex: 1 }} />
        <div className="legend">
          <span><i style={{ background: "var(--added)" }} /> added</span>
          <span><i style={{ background: "var(--removed)" }} /> removed</span>
          <span><i style={{ background: "var(--changed)" }} /> changed</span>
          <span><i style={{ background: "var(--restore)" }} /> reads state</span>
        </div>
      </div>
      <div className={`graph-wrap ${tall ? "tall" : ""}`}>
        <div className="graph-canvas" ref={ref} />
        {picked && <NodeInfo node={picked} />}
        {!elements.length && <div className="empty" style={{ minHeight: "100%" }}>Nothing changed structurally.</div>}
      </div>
    </div>
  );
}

function NodeInfo({ node }: { node: Record<string, unknown> }) {
  const prev = node.previous as { identifying_attributes: unknown } | undefined;
  return (
    <div className="graph-info">
      <div className="mono" style={{ fontWeight: 600, overflowWrap: "anywhere" }}>{String(node.id).split("#").slice(1).join("#") || String(node.id)}</div>
      <div className="muted">
        {String(node.kind)}
        {node.type ? ` · ${node.type}` : ""}
        {node.status && node.status !== "unchanged" ? ` · ${node.status}` : ""}
      </div>
      {node.provider ? <div className="attr">{String(node.provider)}</div> : null}
      {node.identifying_attributes ? (
        <pre className="attr" style={{ margin: "6px 0 0", whiteSpace: "pre-wrap" }}>
          {JSON.stringify(node.identifying_attributes, null, 1)}
        </pre>
      ) : null}
      {prev?.identifying_attributes ? (
        <pre className="attr" style={{ margin: "6px 0 0", whiteSpace: "pre-wrap", color: "var(--removed)" }}>
          was {JSON.stringify(prev.identifying_attributes, null, 1)}
        </pre>
      ) : null}
    </div>
  );
}
