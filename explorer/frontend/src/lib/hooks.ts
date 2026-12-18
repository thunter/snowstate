import { useCallback, useEffect, useState } from "react";

const POLL_MS = 30_000;

/** 30s polling while the tab is visible, off when hidden (saves warehouse time). */
export function usePolling(): number | false {
  const [visible, setVisible] = useState(() => document.visibilityState === "visible");
  useEffect(() => {
    const on = () => setVisible(document.visibilityState === "visible");
    document.addEventListener("visibilitychange", on);
    return () => document.removeEventListener("visibilitychange", on);
  }, []);
  return visible ? POLL_MS : false;
}

export type HashState = Record<string, string | undefined>;

function readHash(): HashState {
  const p = new URLSearchParams(window.location.hash.replace(/^#\/?/, ""));
  return Object.fromEntries(p.entries());
}

/** App state in the URL hash, so any view (a version, a comparison) is a shareable link. */
export function useHashState(): [HashState, (patch: HashState, replace?: boolean) => void] {
  const [state, setState] = useState<HashState>(readHash);
  useEffect(() => {
    const on = () => setState(readHash());
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  const update = useCallback((patch: HashState, replace = false) => {
    const next = { ...readHash(), ...patch };
    const p = new URLSearchParams();
    for (const [k, v] of Object.entries(next)) if (v) p.set(k, v);
    const url = `#/${p.toString()}`;
    if (replace) history.replaceState(null, "", url);
    else history.pushState(null, "", url);
    setState(readHash());
  }, []);
  return [state, update];
}

export function useElementWidth<T extends HTMLElement>(): [(el: T | null) => void, number] {
  const [el, setEl] = useState<T | null>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setWidth(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return [setEl, width];
}
