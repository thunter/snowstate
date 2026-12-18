// The estate-wide resource graph: every state's current graph on one canvas,
// or a chosen set of states with their remote-state neighbours collapsed.
import type { Diff, EstateGraph, GraphEdge, GraphNode } from "../api";

/** Node IDs are "<stateKey>#<address>"; a state's own node ID is the key itself. */
export function stateOf(id: string): string {
  const i = id.indexOf("#");
  return i < 0 ? id : id.slice(0, i);
}

export interface EstateView {
  diff: Diff;
  /** Collapsed states shown only because the focused ones read them, or they read the focus. */
  neighbors: string[];
}

function asDiff(nodes: GraphNode[], edges: GraphEdge[]): Diff {
  const all = (s: GraphNode[]) => s.map((n) => ({ ...n, status: "unchanged" as const }));
  return {
    from: null,
    to: "",
    nodes: all(nodes),
    edges: edges.map((e) => ({ ...e, status: "unchanged" as const })),
    summary: { resources: { added: 0, removed: 0, changed: 0, unchanged: 0 }, dependencies: { added: 0, removed: 0 } },
  };
}

/**
 * focus empty: everything. Otherwise only the focused states' nodes, plus each
 * state linked to them by a remote-state read as a single collapsed node. A read
 * *into* the focus from a neighbour is redrawn from that neighbour's node.
 */
export function estateView(g: EstateGraph, focus: Set<string>): EstateView {
  if (!focus.size) return { diff: asDiff(g.nodes, g.edges), neighbors: [] };
  const inFocus = (id: string) => focus.has(stateOf(id));
  const nodes = g.nodes.filter((n) => inFocus(n.id));
  const neighbors = new Set<string>();
  const edges: GraphEdge[] = [];
  const seen = new Set<string>();
  for (const e of g.edges) {
    const s = inFocus(e.source_id), t = inFocus(e.target_id);
    let edge: GraphEdge | null = null;
    if (s && t) edge = e;
    else if (e.kind === "reads state" && s) {
      neighbors.add(stateOf(e.target_id));
      edge = e;
    } else if (e.kind === "reads state" && t) {
      const from = stateOf(e.source_id);
      neighbors.add(from);
      edge = { ...e, source_id: from };
    }
    if (!edge) continue;
    const k = `${edge.source_id}>${edge.target_id}>${edge.kind}`;
    if (!seen.has(k)) {
      seen.add(k);
      edges.push(edge);
    }
  }
  const neighborNodes: GraphNode[] = [...neighbors].map((key) => ({
    id: key,
    label: key,
    kind: "state",
    parent_id: null,
    type: null,
    provider: null,
    identifying_attributes: null,
  }));
  return { diff: asDiff([...nodes, ...neighborNodes], edges), neighbors: [...neighbors].sort() };
}
