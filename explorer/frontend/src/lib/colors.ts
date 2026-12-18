// Colours shared by D3 and Cytoscape, which can't read CSS variables directly.

const PROJECT_PALETTE = ["#4cc9f0", "#f72585", "#7bd389", "#ffb703", "#b794f6", "#ff8a65", "#64dfdf", "#e9c46a"];

export function projectColor(project: string, all: string[]): string {
  const i = [...new Set(all)].sort().indexOf(project);
  return PROJECT_PALETTE[(i < 0 ? 0 : i) % PROJECT_PALETTE.length];
}

export function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

export function themeColors() {
  return {
    bg: cssVar("--bg"),
    panel: cssVar("--panel"),
    panel2: cssVar("--panel-2"),
    border: cssVar("--border"),
    borderStrong: cssVar("--border-strong"),
    text: cssVar("--text"),
    muted: cssVar("--muted"),
    faint: cssVar("--faint"),
    accent: cssVar("--accent"),
    added: cssVar("--added"),
    removed: cssVar("--removed"),
    changed: cssVar("--changed"),
    restore: cssVar("--restore"),
    lock: cssVar("--lock"),
  };
}
