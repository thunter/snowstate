// Types and fetchers for the backend API. All paths are relative so the app
// works under SAR's URL prefix.

export interface BackendInfo {
  id: string;
  database: string;
  schema: string;
  ready: boolean;
}

export interface StateRow {
  state_key: string;
  project: string;
  serial: number;
  current_version_id: string | null;
  tf_version: string | null;
  created_at: string;
  updated_at: string;
  updated_by: string | null;
  resources: number;
  types: number;
  versions: number;
  lock_ref: string | null;
  lock_who: string | null;
  lock_operation: string | null;
  lock_acquired_at: string | null;
  lock_acquired_by: string | null;
}

export interface Changes {
  added: number;
  removed: number;
  changed: number;
  total: number;
}

export interface Version {
  state_key: string;
  version_id: string;
  serial: number;
  created_at: string;
  created_by: string | null;
  restored_from: string | null;
  is_current: boolean;
  provenance_source: string | null;
  repository_url: string | null;
  commit_sha: string | null;
  git_ref: string | null;
  uncommitted_changes: boolean | null;
  run_url: string | null;
  module_path: string | null;
  changes: Changes | null;
}

export interface VersionDetail extends Omit<Version, "changes"> {
  previous_version_id: string | null;
  next_version_id: string | null;
  outputs: { name: string; type: string | null }[];
}

export interface AuditEvent {
  event_id: string;
  event_time: string;
  principal: string | null;
  action: string;
  state_key: string;
  version_id: string | null;
  lock_ref: string | null;
  result: string;
  http_status: number | null;
}

export interface Lock {
  state_key: string;
  lock_ref: string;
  source: string | null;
  operation: string | null;
  who: string | null;
  tf_version: string | null;
  lock_created: string | null;
  acquired_at: string;
  acquired_by: string | null;
}

export interface Timeline {
  versions: Version[];
  events: AuditEvent[];
  locks: Lock[];
}

export type Status = "added" | "removed" | "changed" | "unchanged";

export interface GraphNode {
  id: string;
  label: string;
  kind: "state" | "module" | "resource" | "data source" | "instance" | "missing" | "output";
  parent_id: string | null;
  type: string | null;
  provider: string | null;
  identifying_attributes: unknown;
  status?: Status;
  previous?: { identifying_attributes: unknown; parent_id: string | null };
}

export interface GraphEdge {
  source_id: string;
  target_id: string;
  kind: "contains" | "dependency" | "reads state";
  dangling: boolean;
  status?: Status;
}

export interface Diff {
  from: string | null;
  to: string;
  nodes: GraphNode[];
  edges: GraphEdge[];
  summary: {
    resources: Record<Status, number>;
    dependencies: { added: number; removed: number };
  };
}

export interface Estate {
  nodes: { state_key: string; project: string; serial: number; updated_at: string; in_graph: boolean; locked: boolean }[];
  edges: { source: string; target: string; backend: string; target_in_graph: boolean; reads: number; via: string[] }[];
}

export interface EstateGraph {
  nodes: (GraphNode & { state_key: string })[];
  edges: (GraphEdge & { state_key: string })[];
}

export interface InventoryRow {
  state_key: string;
  project: string;
  serial: number;
  address: string;
  mode: string;
  resource_type: string;
  resource_name: string;
  module: string | null;
  provider: string | null;
  index_key: string | null;
  status: string | null;
  deposed: string | null;
  identifying_attributes: unknown;
}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

async function get<T>(path: string, params: Record<string, string | undefined> = {}): Promise<T> {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") qs.set(k, v);
  const res = await fetch(`./api/${path}${qs.size ? `?${qs}` : ""}`);
  if (!res.ok) {
    let detail = res.statusText;
    try {
      detail = (await res.json()).detail ?? detail;
    } catch {
      /* not JSON */
    }
    throw new ApiError(res.status, detail);
  }
  return res.json();
}

export const api = {
  backends: () => get<{ default: string | null; backends: BackendInfo[]; hint?: string }>("backends"),
  states: (backend: string) => get<{ states: StateRow[] }>("states", { backend }),
  timeline: (backend: string, keys: string[]) => get<Timeline>("timeline", { backend, keys: keys.join(",") }),
  version: (backend: string, id: string) => get<VersionDetail>(`versions/${encodeURIComponent(id)}`, { backend }),
  diff: (backend: string, to: string, from?: string | null, level = "instance") =>
    get<Diff>("diff", { backend, to, from: from ?? undefined, level }),
  estate: (backend: string) => get<Estate>("estate", { backend }),
  estateGraph: (backend: string) => get<EstateGraph>("estate/graph", { backend, level: "instance" }),
  inventory: (backend: string, q: string) => get<{ rows: InventoryRow[] }>("inventory", { backend, q }),
  whoami: () => get<{ user: string; role: string; account: string }>("whoami"),
};
