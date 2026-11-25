// Turns flat state keys (<prefix>/<workspace>) into the project -> prefix ->
// workspace tree the sidebar shows. snowstate keys always end in a workspace
// segment; the default workspace is the literal "default".
import type { StateRow } from "../api";

export interface PrefixNode {
  prefix: string; // e.g. platform/network
  label: string; // the part after the project, e.g. network
  workspaces: StateRow[];
}

export interface ProjectNode {
  project: string;
  prefixes: PrefixNode[];
}

export function splitKey(key: string): { prefix: string; workspace: string } {
  const i = key.lastIndexOf("/");
  return i < 0 ? { prefix: key, workspace: "default" } : { prefix: key.slice(0, i), workspace: key.slice(i + 1) };
}

// Conventional environment order first, then alphabetical.
const ENV_ORDER = ["dev", "development", "test", "qa", "staging", "stage", "uat", "preprod", "prod", "production", "default"];

export function workspaceRank(ws: string): number {
  const i = ENV_ORDER.indexOf(ws.toLowerCase());
  return i < 0 ? ENV_ORDER.length : i;
}

export function buildTree(states: StateRow[], filter = ""): ProjectNode[] {
  const f = filter.trim().toLowerCase();
  const projects = new Map<string, Map<string, StateRow[]>>();
  for (const s of states) {
    if (f && !s.state_key.toLowerCase().includes(f)) continue;
    const { prefix } = splitKey(s.state_key);
    const project = s.project || prefix.split("/")[0];
    if (!projects.has(project)) projects.set(project, new Map());
    const prefixes = projects.get(project)!;
    if (!prefixes.has(prefix)) prefixes.set(prefix, []);
    prefixes.get(prefix)!.push(s);
  }
  return [...projects.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([project, prefixes]) => ({
      project,
      prefixes: [...prefixes.entries()]
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([prefix, workspaces]) => ({
          prefix,
          label: prefix.startsWith(project + "/") ? prefix.slice(project.length + 1) : prefix,
          workspaces: workspaces.sort(
            (a, b) =>
              workspaceRank(splitKey(a.state_key).workspace) - workspaceRank(splitKey(b.state_key).workspace) ||
              a.state_key.localeCompare(b.state_key),
          ),
        })),
    }));
}

/** The state keys a selection covers: a whole prefix (all workspaces) or one key. */
export function keysForSelection(states: StateRow[], selection: string | null): string[] {
  if (!selection) return [];
  const exact = states.find((s) => s.state_key === selection);
  if (exact) return [exact.state_key];
  return states
    .filter((s) => splitKey(s.state_key).prefix === selection || s.state_key.startsWith(selection + "/"))
    .map((s) => s.state_key)
    .sort((a, b) => workspaceRank(splitKey(a).workspace) - workspaceRank(splitKey(b).workspace) || a.localeCompare(b));
}
