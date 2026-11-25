// Converts an API diff into Cytoscape elements. Containment becomes compound
// nesting (state > module > resource > instance) rather than drawn edges.
import type { ElementDefinition } from "cytoscape";
import type { Diff, GraphNode } from "../api";

export interface GraphOptions {
  focusChanges?: boolean; // only changed nodes, their ancestors and dependency neighbours
  showOutputs?: boolean;
  showInstances?: boolean; // otherwise instances fold into their resource (status already propagated)
}

export function kindClass(kind: string): string {
  return kind.replace(/\s+/g, "-");
}

/** The name snowstate kept for an object, if any (identifying attributes). */
export function displayName(n: Pick<GraphNode, "identifying_attributes">): string | null {
  const a = n.identifying_attributes as Record<string, unknown> | null;
  if (!a || typeof a !== "object") return null;
  for (const k of ["name", "fully_qualified_name", "arn", "self_link"]) {
    if (typeof a[k] === "string") return a[k] as string;
  }
  const input = a["input"] as Record<string, unknown> | undefined;
  if (input && typeof input === "object" && typeof input["name"] === "string") return input["name"] as string;
  return null;
}

export function toElements(d: Diff, opts: GraphOptions = {}): ElementDefinition[] {
  const all = new Map(d.nodes.map((n) => [n.id, n]));
  // Folding: an instance's edges move to its resource.
  const fold = (id: string) => {
    const n = all.get(id);
    return !opts.showInstances && n?.kind === "instance" && n.parent_id ? n.parent_id : id;
  };
  let nodes = d.nodes.filter(
    (n) => (opts.showOutputs || n.kind !== "output") && (opts.showInstances || n.kind !== "instance"),
  );
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const seenEdge = new Set<string>();
  const deps = d.edges
    .filter((e) => e.kind !== "contains")
    .map((e) => ({ ...e, source_id: fold(e.source_id), target_id: fold(e.target_id) }))
    .filter((e) => {
      const k = `${e.source_id}>${e.target_id}>${e.kind}`;
      if (e.source_id === e.target_id || seenEdge.has(k)) return false;
      seenEdge.add(k);
      return true;
    });

  if (opts.focusChanges) {
    const keep = new Set<string>();
    for (const n of nodes) if (n.status && n.status !== "unchanged") keep.add(n.id);
    for (const e of deps) {
      if (keep.has(e.source_id) || keep.has(e.target_id) || (e.status && e.status !== "unchanged")) {
        keep.add(e.source_id);
        keep.add(e.target_id);
      }
    }
    for (const id of [...keep]) {
      let p = byId.get(id)?.parent_id;
      while (p && !keep.has(p)) {
        keep.add(p);
        p = byId.get(p)?.parent_id;
      }
    }
    nodes = nodes.filter((n) => keep.has(n.id));
  }

  const ids = new Set(nodes.map((n) => n.id));
  const els: ElementDefinition[] = nodes.map((n) => ({
    group: "nodes",
    data: {
      id: n.id,
      label: n.label,
      name: displayName(n),
      kind: n.kind,
      type: n.type,
      status: n.status ?? "unchanged",
      parent: n.parent_id && ids.has(n.parent_id) ? n.parent_id : undefined,
    },
    classes: `${kindClass(n.kind)} ${n.status ?? "unchanged"}`,
  }));

  for (const e of deps) {
    if (!ids.has(e.source_id)) continue;
    if (!ids.has(e.target_id)) {
      if (e.kind !== "reads state") continue;
      // Another state this one reads: a node outside the compound tree.
      ids.add(e.target_id);
      els.push({
        group: "nodes",
        data: { id: e.target_id, label: e.target_id.replace(/^.*#state:/, ""), kind: "external", status: "unchanged" },
        classes: "external unchanged",
      });
    }
    els.push({
      group: "edges",
      data: {
        id: `${e.source_id}->${e.target_id}:${e.kind}`,
        source: e.source_id,
        target: e.target_id,
        kind: e.kind,
        status: e.status ?? "unchanged",
      },
      classes: `${kindClass(e.kind)} ${e.status ?? "unchanged"}${e.dangling ? " dangling" : ""}`,
    });
  }
  return els;
}
