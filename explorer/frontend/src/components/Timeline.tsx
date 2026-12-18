import { useEffect, useMemo, useRef, useState } from "react";
import * as d3 from "d3";
import type { Lock, Timeline as TimelineData, Version } from "../api";
import { splitKey } from "../lib/tree";
import { useElementWidth } from "../lib/hooks";
import { themeColors } from "../lib/colors";
import {
  auditMarkers,
  changeRadius,
  humanDuration,
  isMainRef,
  shortRef,
  shortSha,
  versionKind,
  type Marker,
} from "../lib/timeline";

interface Props {
  keys: string[];
  data: TimelineData;
  selected: string | null;
  showAudit: boolean;
  onSelect: (versionId: string) => void;
}

const LANE_H = 64;
const LABEL_W = 170;
const AXIS_H = 28;
const PAD_R = 24;

type Tip = { x: number; y: number; v?: Version; m?: Marker; l?: Lock } | null;

export default function Timeline({ keys, data, selected, showAudit, onSelect }: Props) {
  const svgRef = useRef<SVGSVGElement>(null);
  const [wrapRef, width] = useElementWidth<HTMLDivElement>();
  const [tip, setTip] = useState<Tip>(null);
  const seen = useRef<Set<string>>(new Set());
  const zoomRef = useRef<d3.ZoomTransform>(d3.zoomIdentity);

  const byKey = useMemo(() => {
    const m = new Map<string, Version[]>();
    for (const k of keys) m.set(k, []);
    for (const v of data.versions) m.get(v.state_key)?.push(v);
    return m;
  }, [keys, data.versions]);

  const markers = useMemo(
    () => auditMarkers(data.events, new Set(data.locks.map((l) => l.lock_ref))),
    [data.events, data.locks],
  );

  const height = AXIS_H + keys.length * LANE_H + 8;

  // A different selection starts unzoomed. Declared before the render effect so it runs first.
  const keySig = keys.join("|");
  useEffect(() => {
    zoomRef.current = d3.zoomIdentity;
  }, [keySig]);

  useEffect(() => {
    if (!svgRef.current || width < 200) return;
    const svg = d3.select<SVGSVGElement, unknown>(svgRef.current);
    const c = themeColors();
    const now = new Date();
    const times = data.versions.map((v) => new Date(v.created_at));
    const [lo, hi] = d3.extent(times) as [Date | undefined, Date | undefined];
    const start = lo ?? d3.timeDay.offset(now, -7);
    const span = Math.max((hi ?? now).getTime() - start.getTime(), 3600_000);
    // The full domain runs to now (so open locks and "now" are reachable), but a
    // new selection opens framed on its versions.
    const pad = span * 0.04;
    const dataLo = new Date(start.getTime() - pad);
    const dataHi = new Date((hi ?? now).getTime() + pad);
    const x0 = d3
      .scaleTime()
      .domain([dataLo, new Date(Math.max(now.getTime() + pad * 0.5, dataHi.getTime()))])
      .range([LABEL_W + 14, width - PAD_R]);
    if (zoomRef.current === d3.zoomIdentity && data.locks.filter((l) => keys.includes(l.state_key)).length === 0) {
      const k = (x0.range()[1] - x0.range()[0]) / (x0(dataHi) - x0(dataLo));
      if (k > 1.05) zoomRef.current = d3.zoomIdentity.translate(x0.range()[0] - k * x0(dataLo), 0).scale(k);
    }

    svg.selectAll("*").remove();
    svg.attr("viewBox", `0 0 ${width} ${height}`).attr("height", height);

    const defs = svg.append("defs");
    defs.append("clipPath").attr("id", "tl-clip").append("rect")
      .attr("x", LABEL_W).attr("y", 0).attr("width", width - LABEL_W - PAD_R + 12).attr("height", height);
    const glow = defs.append("filter").attr("id", "tl-glow").attr("x", "-50%").attr("y", "-50%").attr("width", "200%").attr("height", "200%");
    glow.append("feGaussianBlur").attr("stdDeviation", 2.5).attr("result", "b");
    const merge = glow.append("feMerge");
    merge.append("feMergeNode").attr("in", "b");
    merge.append("feMergeNode").attr("in", "SourceGraphic");

    // Lanes
    const lanes = svg.append("g");
    keys.forEach((k, i) => {
      const y = AXIS_H + i * LANE_H;
      lanes.append("rect").attr("class", "lane-bg").attr("x", 0).attr("y", y + 4).attr("width", width).attr("height", LANE_H - 8).attr("rx", 8)
        .style("opacity", i % 2 ? 0.25 : 0.45);
      const { prefix, workspace } = splitKey(k);
      const vs = byKey.get(k) ?? [];
      const full = keys.length > 1 && new Set(keys.map((kk) => splitKey(kk).prefix)).size === 1 ? workspace : `${prefix}/${workspace}`;
      lanes.append("text").attr("class", "lane-label").attr("x", 12).attr("y", y + LANE_H / 2 - 2)
        .text(full.length > 20 ? "…" + full.slice(-19) : full).append("title").text(k);
      lanes.append("text").attr("class", "lane-sub").attr("x", 12).attr("y", y + LANE_H / 2 + 13).text(`${vs.length} versions`);
    });

    const axisG = svg.append("g").attr("class", "axis").attr("transform", `translate(0,${AXIS_H - 6})`);
    const plot = svg.append("g").attr("clip-path", "url(#tl-clip)");
    const threads = plot.append("g");
    const arcs = plot.append("g");
    const lockG = plot.append("g");
    const markG = plot.append("g");
    const dotG = plot.append("g");
    const nowLine = plot.append("line").attr("class", "now-line").attr("y1", AXIS_H - 6).attr("y2", height);

    const laneY = (k: string) => AXIS_H + keys.indexOf(k) * LANE_H + LANE_H / 2;
    const fill = (v: Version, first: boolean) => {
      switch (versionKind(v, first)) {
        case "restore":
          return c.restore;
        case "first":
          return c.added;
        case "local":
          return c.changed;
        default:
          return c.accent;
      }
    };

    const render = (x: d3.ScaleTime<number, number>) => {
      axisG.call(d3.axisTop(x).ticks(Math.max(2, Math.floor(width / 120))).tickSizeOuter(0) as never);
      nowLine.attr("x1", x(now)).attr("x2", x(now));

      // Threads joining a state's versions in order.
      threads.selectAll("path").data(keys).join("path").attr("class", "thread")
        .attr("d", (k) => {
          const vs = byKey.get(k) ?? [];
          if (vs.length < 1) return null;
          const y = laneY(k);
          const last = vs[vs.length - 1];
          return `M${x(new Date(vs[0].created_at))},${y}H${x(new Date(last.created_at))}`;
        });

      // Restores: an arc back to the version they restored.
      const byId = new Map(data.versions.map((v) => [v.version_id, v]));
      const restores = data.versions.filter((v) => v.restored_from && byId.has(v.restored_from));
      arcs.selectAll("path").data(restores).join("path").attr("class", "restore-arc")
        .attr("d", (v) => {
          const from = byId.get(v.restored_from!)!;
          const x1 = x(new Date(from.created_at)), x2 = x(new Date(v.created_at)), y = laneY(v.state_key);
          const h = Math.min(LANE_H / 2 - 4, Math.abs(x2 - x1) / 2 + 6);
          return `M${x2},${y} C${x2},${y - h} ${x1},${y - h} ${x1},${y}`;
        });

      // Open locks: a bar from acquisition to now.
      const locks = data.locks.filter((l) => keys.includes(l.state_key));
      const lockSel = lockG.selectAll<SVGGElement, Lock>("g").data(locks, (l) => l.lock_ref).join((enter) => {
        const g = enter.append("g");
        g.append("rect").attr("class", "lock-bar").attr("rx", 4);
        g.append("text").attr("class", "lock-label");
        return g;
      });
      lockSel.select("rect")
        .attr("x", (l) => x(new Date(l.acquired_at)))
        .attr("y", (l) => laneY(l.state_key) - 14)
        .attr("width", (l) => Math.max(6, x(now) - x(new Date(l.acquired_at))))
        .attr("height", 28)
        .on("mousemove", (ev, l) => setTip({ x: ev.clientX, y: ev.clientY, l }))
        .on("mouseleave", () => setTip(null));
      lockSel.select("text")
        .attr("x", () => Math.min(x(now), width - PAD_R) - 4)
        .attr("y", (l) => laneY(l.state_key) - 18)
        .attr("text-anchor", "end")
        .text((l) => `LOCKED ${humanDuration(now.getTime() - new Date(l.acquired_at).getTime())}`);

      // Audit markers.
      const ms = showAudit ? markers.filter((m) => keys.includes(m.state_key)) : [];
      const markColor = (m: Marker) =>
        m.kind === "failed" ? c.removed : m.kind === "force-unlock" ? c.removed : m.kind === "abandoned" ? c.lock : c.faint;
      markG.selectAll<SVGPathElement, Marker>("path").data(ms, (m) => m.event.event_id).join("path")
        .attr("d", d3.symbol(d3.symbolTriangle, 46)() as string)
        .attr("transform", (m) => `translate(${x(m.time)},${laneY(m.state_key) + 20}) rotate(180)`)
        .attr("fill", markColor)
        .style("cursor", "help")
        .on("mousemove", (ev, m) => setTip({ x: ev.clientX, y: ev.clientY, m }))
        .on("mouseleave", () => setTip(null));

      // Version dots: size = change magnitude, colour = kind, hollow = branch apply.
      const first = new Set([...byKey.values()].map((vs) => vs[0]?.version_id));
      dotG.selectAll<SVGCircleElement, Version>("circle").data(data.versions, (v) => v.version_id).join(
        (enter) => enter.append("circle").attr("class", (v) => `dot ${seen.current.size && !seen.current.has(v.version_id) ? "fresh" : ""}`),
      )
        .attr("cx", (v) => x(new Date(v.created_at)))
        .attr("cy", (v) => laneY(v.state_key))
        .attr("r", (v) => changeRadius(v))
        .attr("fill", (v) => (v.git_ref && !isMainRef(v.git_ref) ? c.panel : fill(v, first.has(v.version_id))))
        .attr("stroke", (v) => fill(v, first.has(v.version_id)))
        .attr("filter", (v) => (v.is_current ? "url(#tl-glow)" : null))
        .classed("selected", (v) => v.version_id === selected)
        .style("transform-origin", (v) => `${x(new Date(v.created_at))}px ${laneY(v.state_key)}px`)
        .on("click", (_, v) => onSelect(v.version_id))
        .on("mousemove", (ev, v) => setTip({ x: ev.clientX, y: ev.clientY, v }))
        .on("mouseleave", () => setTip(null));
    };

    const zoom = d3.zoom<SVGSVGElement, unknown>()
      .scaleExtent([1, 400])
      .translateExtent([[LABEL_W + 14, 0], [width - PAD_R, height]])
      .extent([[LABEL_W + 14, 0], [width - PAD_R, height]])
      .on("zoom", (ev) => {
        zoomRef.current = ev.transform;
        render(ev.transform.rescaleX(x0));
      });
    svg.call(zoom).on("dblclick.zoom", null);
    svg.call(zoom.transform, zoomRef.current);
    render(zoomRef.current.rescaleX(x0));
    data.versions.forEach((v) => seen.current.add(v.version_id));
  }, [width, height, keys, byKey, data, markers, selected, showAudit, onSelect]);

  return (
    <div className="timeline" ref={wrapRef}>
      <svg ref={svgRef} />
      {tip && <TimelineTip tip={tip} />}
    </div>
  );
}

function TimelineTip({ tip }: { tip: NonNullable<Tip> }) {
  const style = { left: tip.x + 14, top: tip.y + 14 };
  if (tip.v) {
    const v = tip.v;
    const ref = shortRef(v.git_ref);
    return (
      <div className="tooltip" style={style}>
        <div className="row">
          <b className="mono">#{v.serial}</b>
          <span className="muted">{new Date(v.created_at).toLocaleString()}</span>
        </div>
        <div className="row">
          <span>{v.created_by}</span>
          {ref && <span className={`chip ${isMainRef(v.git_ref) ? "main" : "branch"}`}>{ref}</span>}
        </div>
        {v.restored_from && <div className="chip restore">restored</div>}
        {v.changes && (
          <div className="delta">
            <span className="a">+{v.changes.added}</span> <span className="r">−{v.changes.removed}</span>{" "}
            <span className="c">~{v.changes.changed}</span> <span className="muted">· {v.changes.total} objects</span>
          </div>
        )}
        {v.commit_sha && <div className="mono muted">{shortSha(v.commit_sha)}</div>}
      </div>
    );
  }
  if (tip.l) {
    const l = tip.l;
    return (
      <div className="tooltip" style={style}>
        <b style={{ color: "var(--lock)" }}>Locked</b> since {new Date(l.acquired_at).toLocaleString()}
        <div>{l.acquired_by ?? l.who}</div>
        <div className="muted">{l.operation}</div>
        <div className="muted">No write has followed: possibly an abandoned apply.</div>
      </div>
    );
  }
  const m = tip.m!;
  const label: Record<Marker["kind"], string> = {
    lock: "Lock without a write (plan or failed apply)",
    abandoned: "Lock still held",
    "force-unlock": "Force-unlocked",
    restore: "Restore",
    failed: `Failed ${m.event.action} (HTTP ${m.event.http_status ?? "?"})`,
  };
  return (
    <div className="tooltip" style={style}>
      <b>{label[m.kind]}</b>
      <div>{m.event.principal}</div>
      <div className="muted">{m.time.toLocaleString()}</div>
    </div>
  );
}
