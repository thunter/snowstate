import { describe, expect, it } from "vitest";
import type { StateRow, Version, Diff, GraphNode } from "../api";
import { buildTree, keysForSelection, splitKey } from "./tree";
import { changeRadius, commitUrl, shortRef, versionKind, auditMarkers } from "./timeline";
import { displayName, toElements } from "./graph";

const st = (state_key: string, project = state_key.split("/")[0]): StateRow =>
  ({ state_key, project, serial: 1, updated_at: "2026-01-01T00:00:00Z" }) as StateRow;

describe("tree", () => {
  const states = [st("platform/network/prod"), st("platform/network/dev"), st("platform/network/staging"), st("data/warehouse/prod")];

  it("splits prefix and workspace", () => {
    expect(splitKey("platform/network/prod")).toEqual({ prefix: "platform/network", workspace: "prod" });
  });

  it("groups by project and orders workspaces dev, staging, prod", () => {
    const t = buildTree(states);
    expect(t.map((p) => p.project)).toEqual(["data", "platform"]);
    const net = t[1].prefixes[0];
    expect(net.label).toBe("network");
    expect(net.workspaces.map((w) => splitKey(w.state_key).workspace)).toEqual(["dev", "staging", "prod"]);
  });

  it("filters", () => {
    expect(buildTree(states, "ware").map((p) => p.project)).toEqual(["data"]);
  });

  it("selecting a prefix covers all its workspaces, a key only itself", () => {
    expect(keysForSelection(states, "platform/network")).toEqual([
      "platform/network/dev",
      "platform/network/staging",
      "platform/network/prod",
    ]);
    expect(keysForSelection(states, "data/warehouse/prod")).toEqual(["data/warehouse/prod"]);
    expect(keysForSelection(states, null)).toEqual([]);
  });
});

describe("timeline helpers", () => {
  const v = (p: Partial<Version>): Version => ({ provenance_source: "github-actions", changes: null, restored_from: null, ...p }) as Version;

  it("classifies versions", () => {
    expect(versionKind(v({ restored_from: "x" }), false)).toBe("restore");
    expect(versionKind(v({}), true)).toBe("first");
    expect(versionKind(v({ provenance_source: "git" }), false)).toBe("local");
    expect(versionKind(v({}), false)).toBe("apply");
  });

  it("radius grows with change and is clamped", () => {
    const small = changeRadius(v({ changes: { added: 1, removed: 0, changed: 0, total: 5 } }));
    const big = changeRadius(v({ changes: { added: 400, removed: 0, changed: 0, total: 400 } }));
    expect(changeRadius(v({}))).toBe(5);
    expect(small).toBeGreaterThan(5);
    expect(big).toBe(16);
  });

  it("refs and commit links", () => {
    expect(shortRef("refs/heads/feature/x")).toBe("feature/x");
    expect(commitUrl("https://github.com/o/r", "abc")).toBe("https://github.com/o/r/commit/abc");
    expect(commitUrl("/Users/me/repo.git", "abc")).toBeNull();
  });

  it("flags locks that never wrote, and still-held locks", () => {
    const ev = (action: string, lock_ref: string, event_id: string, result = "OK") =>
      ({ action, lock_ref, event_id, result, event_time: "2026-01-01T00:00:00Z", state_key: "k" }) as never;
    const m = auditMarkers(
      [ev("LOCK", "a", "1"), ev("PUT", "a", "2"), ev("LOCK", "b", "3"), ev("LOCK", "c", "4"), ev("PUT", "d", "5", "ERROR")],
      new Set(["c"]),
    );
    expect(m.map((x) => [x.event.event_id, x.kind])).toEqual([
      ["3", "lock"],
      ["4", "abandoned"],
      ["5", "failed"],
    ]);
  });
});

describe("graph elements", () => {
  const diff: Diff = {
    from: "a",
    to: "b",
    summary: { resources: { added: 1, removed: 0, changed: 0, unchanged: 1 }, dependencies: { added: 0, removed: 0 } },
    nodes: [
      { id: "s", label: "s", kind: "state", parent_id: null, type: null, provider: null, identifying_attributes: null, status: "unchanged" },
      { id: "s#a", label: "a", kind: "resource", parent_id: "s", type: "t", provider: null, identifying_attributes: null, status: "unchanged" },
      { id: "s#b", label: "b", kind: "resource", parent_id: "s", type: "t", provider: null, identifying_attributes: { input: { name: "B" } }, status: "added" },
      { id: "s#c", label: "c", kind: "resource", parent_id: "s", type: "t", provider: null, identifying_attributes: null, status: "unchanged" },
      { id: "s#output.o", label: "o", kind: "output", parent_id: "s", type: null, provider: null, identifying_attributes: null, status: "unchanged" },
    ],
    edges: [
      { source_id: "s", target_id: "s#a", kind: "contains", dangling: false, status: "unchanged" },
      { source_id: "s#b", target_id: "s#a", kind: "dependency", dangling: false, status: "added" },
      { source_id: "s#a", target_id: "other#state:x", kind: "reads state", dangling: true, status: "unchanged" },
    ],
  };

  it("nests by parent, drops contains edges and outputs by default", () => {
    const els = toElements(diff);
    const ids = els.map((e) => e.data.id);
    expect(ids).not.toContain("s#output.o");
    expect(els.find((e) => e.data.id === "s#a")!.data.parent).toBe("s");
    expect(els.filter((e) => e.group === "edges").map((e) => e.data.kind)).toEqual(["dependency", "reads state"]);
    expect(els.find((e) => e.data.id === "other#state:x")!.classes).toContain("external");
  });

  it("focus keeps changes, their neighbours and ancestors", () => {
    const ids = toElements(diff, { focusChanges: true }).map((e) => e.data.id);
    expect(ids).toEqual(expect.arrayContaining(["s", "s#a", "s#b"]));
    expect(ids).not.toContain("s#c");
  });

  it("finds a display name in identifying attributes", () => {
    expect(displayName({ identifying_attributes: { input: { name: "B" } } })).toBe("B");
    expect(displayName({ identifying_attributes: { name: "N" } })).toBe("N");
    expect(displayName({ identifying_attributes: null })).toBeNull();
  });
});

import { estateView, stateOf } from "./estate";

describe("estate view", () => {
  const n = (id: string, kind: GraphNode["kind"] = "resource", parent: string | null = null) =>
    ({ id, label: id, kind, parent_id: parent, type: null, provider: null, identifying_attributes: null, state_key: stateOf(id) }) as never;
  const e = (s: string, t: string, kind = "dependency") => ({ source_id: s, target_id: t, kind, dangling: false, state_key: stateOf(s) }) as never;
  const g = {
    nodes: [n("net", "state"), n("net#vpc", "resource", "net"), n("app", "state"), n("app#svc", "resource", "app"), n("db", "state"), n("db#x", "resource", "db")],
    edges: [e("app#svc", "net", "reads state"), e("db#x", "app", "reads state"), e("net#vpc", "net", "contains")],
  };

  it("shows everything with no focus", () => {
    const v = estateView(g, new Set());
    expect(v.diff.nodes).toHaveLength(6);
    expect(v.neighbors).toEqual([]);
  });

  it("collapses the states the focus reads and the states that read it", () => {
    const v = estateView(g, new Set(["app"]));
    expect(v.neighbors).toEqual(["db", "net"]);
    const ids = v.diff.nodes.map((x) => x.id).sort();
    expect(ids).toEqual(["app", "app#svc", "db", "net"]); // neighbours collapsed: no db#x / net#vpc
    const reads = v.diff.edges.map((x) => `${x.source_id}>${x.target_id}`).sort();
    expect(reads).toEqual(["app#svc>net", "db>app"]); // the read into the focus starts at the neighbour
  });
});
