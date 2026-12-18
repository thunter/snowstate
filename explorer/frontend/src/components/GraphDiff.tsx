import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Core, NodeSingular, StylesheetJson } from "cytoscape";
import cytoscape from "../lib/cy";
import type { Diff } from "../api";
import { toElements } from "../lib/graph";
import { themeColors } from "../lib/colors";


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
    {
      selector: "edge.reads-state",
      style: { "line-color": c.restore, "target-arrow-color": c.restore, "line-style": "dashed", width: 3, "arrow-scale": 1.2, opacity: 1, "z-index": 10 },
    },
    { selector: "edge.dangling", style: { "line-style": "dotted" } },
    { selector: "edge.added", style: { "line-color": c.added, "target-arrow-color": c.added, width: 2 } },
    { selector: "edge.removed", style: { "line-color": c.removed, "target-arrow-color": c.removed, "line-style": "dashed", width: 2 } },
    { selector: ".faded", style: { opacity: 0.15 } },
    { selector: "node:selected", style: { "border-color": c.text, "border-width": 2.5 } },
    {
      selector: "node.neighbor",
      style: { shape: "hexagon", "border-style": "dashed", height: 30, "background-opacity": 0.15, "font-size": 10 },
    },
  ] as StylesheetJson;
}

export type Frame = "changes" | "fit";

interface GraphViewProps {
  diff: Diff;
  /** What the graph opens on: the changed nodes, or the whole graph. */
  frame?: Frame;
  tall?: boolean;
  /** Default for "Changes only"; omitted hides the toggle (nothing to focus on). */
  focusDefault?: boolean;
  /** Extra styling once elements exist, e.g. project colours. */
  decorate?: (cy: Core) => void;
  /** Card for a tapped node; defaults to its identity and attributes. */
  renderCard?: (node: Record<string, unknown>) => ReactNode;
  onNodeDoubleTap?: (id: string) => void;
  toolbarExtra?: ReactNode;
  title?: string;
}

const LAYOUT = {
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
};

function frameChanges(cy: Core) {
  const changed = cy.nodes(".added, .removed, .changed").filter((n: NodeSingular) => !n.isParent());
  cy.fit(changed.length ? changed.closedNeighborhood() : undefined, 30);
  if (cy.zoom() < 0.55) {
    cy.zoom(0.55);
    cy.center(changed.length ? changed : cy.nodes());
  }
}

/** A Cytoscape graph of a diff, with its toolbar, node card and full-screen mode. */
export function GraphView({ diff, frame = "changes", tall, focusDefault, decorate, renderCard, onNodeDoubleTap, toolbarExtra, title }: GraphViewProps) {
  const ref = useRef<HTMLDivElement>(null);
  const cyRef = useRef<Core | null>(null);
  const [focus, setFocus] = useState(!!focusDefault);
  const [outputs, setOutputs] = useState(false);
  const [instances, setInstances] = useState(false);
  const [full, setFull] = useState(false);
  const [picked, setPicked] = useState<Record<string, unknown> | null>(null);
  const hasChanges = useMemo(() => diff.nodes.some((n) => n.status && n.status !== "unchanged"), [diff.nodes]);
  const elements = useMemo(
    () => toElements(diff, { focusChanges: focus && hasChanges, showOutputs: outputs, showInstances: instances }),
    [diff, focus, outputs, instances, hasChanges],
  );
  // Read inside the effect without re-running the layout when they change identity.
  const live = useRef({ decorate, onNodeDoubleTap, frame, full });
  live.current = { decorate, onNodeDoubleTap, frame, full };

  useEffect(() => {
    if (!ref.current) return;
    const cy = cytoscape({ container: ref.current, elements, style: stylesheet(), wheelSensitivity: 0.25, minZoom: 0.05, maxZoom: 3 });
    cyRef.current = cy;
    live.current.decorate?.(cy);
    const layout = cy.layout(LAYOUT as never);
    // Full screen has room for everything; the panel frames what changed.
    layout.one("layoutstop", () =>
      live.current.full || live.current.frame === "fit" ? cy.fit(undefined, 30) : frameChanges(cy),
    );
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
    cy.on("dbltap", "node", (ev) => live.current.onNodeDoubleTap?.(ev.target.id()));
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

  // Entering or leaving full screen resizes the canvas; refit to the new space.
  useEffect(() => {
    const cy = cyRef.current;
    if (!cy) return;
    cy.resize();
    if (full || frame === "fit") cy.fit(undefined, 30);
    else frameChanges(cy);
  }, [full, frame]);

  useEffect(() => {
    if (!full) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setFull(false);
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [full]);

  return (
    <div className={`graph-shell ${full ? "fullscreen" : ""}`}>
      <div className="graph-toolbar" style={{ marginBottom: 8 }}>
        {full && title && <h3 className="mono" style={{ margin: "0 10px 0 0" }}>{title}</h3>}
        {toolbarExtra}
        {focusDefault !== undefined && hasChanges && (
          <button className={`btn ${focus ? "active" : ""}`} onClick={() => setFocus(!focus)} title="Show only what changed, with context">
            Changes only
          </button>
        )}
        <button className={`btn ${instances ? "active" : ""}`} onClick={() => setInstances(!instances)} title="Show each for_each / count instance">
          Instances
        </button>
        <button className={`btn ${outputs ? "active" : ""}`} onClick={() => setOutputs(!outputs)}>
          Outputs
        </button>
        <button className="btn" onClick={() => cyRef.current?.fit(undefined, 30)}>
          Fit
        </button>
        {hasChanges && (
          <button className="btn" onClick={() => cyRef.current && frameChanges(cyRef.current)}>
            Frame changes
          </button>
        )}
        <div style={{ flex: 1 }} />
        {hasChanges && (
          <div className="legend">
            <span><i style={{ background: "var(--added)" }} /> added</span>
            <span><i style={{ background: "var(--removed)" }} /> removed</span>
            <span><i style={{ background: "var(--changed)" }} /> changed</span>
            <span><i style={{ background: "var(--restore)" }} /> reads state</span>
          </div>
        )}
        <button className="btn" onClick={() => setFull(!full)} title={full ? "Exit full screen (Esc)" : "Full screen"}>
          {full ? "✕ Close" : "⛶ Full screen"}
        </button>
      </div>
      <div className={`graph-wrap ${tall ? "tall" : ""}`}>
        <div className="graph-canvas" ref={ref} />
        {picked && (renderCard ? renderCard(picked) : <NodeInfo node={picked} />)}
        {!elements.length && <div className="empty" style={{ minHeight: "100%" }}>Nothing changed structurally.</div>}
      </div>
    </div>
  );
}

export default function GraphDiff({ diff }: { diff: Diff }) {
  return (
    <GraphView
      diff={diff}
      frame="changes"
      focusDefault={diff.summary.resources.unchanged > 40}
      title={diff.nodes.find((n) => n.kind === "state")?.id}
    />
  );
}

export function NodeInfo({ node, children }: { node: Record<string, unknown>; children?: ReactNode }) {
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
      {children}
    </div>
  );
}
