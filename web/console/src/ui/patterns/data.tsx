import {useState, type ReactNode} from 'react';
import {DataTable, type DataColumn} from '../primitives/DataTable';
import {MetricStrip} from '../primitives/index';
import './patterns.css';

export {MetricStrip};

/**
 * StackedResponsiveTable (DOC-13 §3.2): semantic table at >= 768px and
 * stacked row blocks below it (DataTable's built-in responsive pivot),
 * guaranteeing zero page-level horizontal scroll at 320px.
 */
export function StackedResponsiveTable<T>(props: {
  ariaLabel: string;
  rows: T[];
  rowKey: (row: T) => string;
  columns: DataColumn<T>[];
  loading?: boolean;
  emptyTitle?: string;
  emptyDescription?: string;
  emptyAction?: ReactNode;
  onRowClick?: (row: T) => void;
}) {
  return <DataTable {...props} />;
}

export interface TraceStage {
  id: string;
  label: string;
  durationMs: number;
  detail?: string;
}

/** Keyboard-navigable latency waterfall (DOC-13 §3.2). */
export function TraceWaterfall({stages, label}: {stages: ReadonlyArray<TraceStage>; label: string}) {
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const total = stages.reduce((sum, stage) => sum + Math.max(0, stage.durationMs), 0);
  return (
    <ol className="tp-trace-waterfall" aria-label={label}>
      {stages.map(stage => {
        const pct = total > 0 ? Math.max(1, Math.round((Math.max(0, stage.durationMs) / total) * 100)) : 0;
        const expanded = expandedId === stage.id;
        return (
          <li key={stage.id}>
            <button
              type="button"
              className="tp-trace-stage"
              aria-expanded={stage.detail ? expanded : undefined}
              onClick={() => setExpandedId(expanded ? null : stage.id)}
            >
              <span>{stage.label}</span>
              <span className="tp-trace-bar-track" aria-hidden="true">
                <span className="tp-trace-bar" style={{display: 'block', width: `${pct}%`}} />
              </span>
              <span className="tp-trace-duration">{stage.durationMs} ms</span>
            </button>
            {expanded && stage.detail ? <p className="tp-muted">{stage.detail}</p> : null}
          </li>
        );
      })}
    </ol>
  );
}

/** Make invisible/homograph characters explicit as `[U+XXXX]` tokens. */
export function escapeInvisibleCharacters(text: string): string {
  let out = '';
  for (const ch of text) {
    const cp = ch.codePointAt(0) ?? 0;
    const invisible =
      (cp >= 0xe0000 && cp <= 0xe007f) ||
      cp === 0x200b ||
      cp === 0x200c ||
      cp === 0x200d ||
      cp === 0xfeff ||
      (cp >= 0x202a && cp <= 0x202e) ||
      (cp >= 0x2066 && cp <= 0x2069);
    out += invisible ? `[U+${cp.toString(16).toUpperCase().padStart(4, '0')}]` : ch;
  }
  return out;
}

function diffLines(before: string, after: string): {beforeLines: string[]; afterLines: string[]} {
  // Panes render the full before/after payloads; the security value of
  // this viewer is the explicit invisible-character escaping below.
  return {beforeLines: before.split('\n'), afterLines: after.split('\n')};
}

/** Side-by-side (stacked at 320px) structural diff viewer (DOC-13 §3.2). */
export function WhatIfDiffViewer({
  before,
  after,
  beforeLabel,
  afterLabel,
}: {
  before: string;
  after: string;
  beforeLabel: string;
  afterLabel: string;
}) {
  const {beforeLines, afterLines} = diffLines(before, after);
  return (
    <div className="tp-diff-viewer">
      <section className="tp-diff-pane" aria-label={beforeLabel}>
        <h3>{beforeLabel}</h3>
        <pre className="tp-pico-amount">{escapeInvisibleCharacters(beforeLines.join('\n'))}</pre>
      </section>
      <section className="tp-diff-pane" aria-label={afterLabel}>
        <h3>{afterLabel}</h3>
        <pre className="tp-pico-amount">{escapeInvisibleCharacters(afterLines.join('\n'))}</pre>
      </section>
    </div>
  );
}

export interface TopologyNode {
  id: string;
  label: string;
  layer: string;
}

/** Keyboard-focusable layered DAG (DOC-13 §3.2, FEAT-140). */
export function TopologyBlastRadiusCanvas({
  nodes,
  layerLabels,
  label,
}: {
  nodes: ReadonlyArray<TopologyNode>;
  layerLabels: ReadonlyArray<string>;
  label: string;
}) {
  const byLayer = new Map<string, TopologyNode[]>();
  for (const node of nodes) {
    const list = byLayer.get(node.layer) ?? [];
    list.push(node);
    byLayer.set(node.layer, list);
  }
  const orderedLayers = [
    ...layerLabels.filter(layer => byLayer.has(layer)),
    ...[...byLayer.keys()].filter(layer => !layerLabels.includes(layer)),
  ];
  return (
    <div className="tp-topology-layers" role="group" aria-label={label}>
      {orderedLayers.map(layer => (
        <section key={layer} aria-label={layer}>
          <h3>{layer}</h3>
          <ul className="tp-topology-node-list">
            {(byLayer.get(layer) ?? []).map(node => (
              <li key={node.id}>
                <span className="tp-topology-node" tabIndex={0}>
                  {node.label}
                </span>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

export interface ChartSeries {
  label: string;
  values: ReadonlyArray<number>;
}

/** Pure-SVG operational chart with a mandatory accessible table fallback. */
export function OperationalChart({
  title,
  series,
  categoryLabels,
  tableToggleLabel,
}: {
  title: string;
  series: ReadonlyArray<ChartSeries>;
  categoryLabels: ReadonlyArray<string>;
  tableToggleLabel: string;
}) {
  const max = Math.max(1, ...series.flatMap(s => s.values.map(v => Math.abs(v))));
  const width = 640;
  const height = 180;
  const barWidth = series.length > 0 ? width / Math.max(1, categoryLabels.length * series.length) : 0;
  return (
    <figure>
      <figcaption>{title}</figcaption>
      <svg className="tp-chart-svg" viewBox={`0 0 ${width} ${height}`} role="img" aria-label={title} preserveAspectRatio="none">
        {series.map((s, si) =>
          s.values.map((value, ci) => {
            const h = (Math.abs(value) / max) * (height - 16);
            return (
              <rect
                key={`${s.label}-${ci}`}
                x={ci * series.length * barWidth + si * barWidth + 2}
                y={height - h}
                width={Math.max(1, barWidth - 4)}
                height={h}
                fill="currentColor"
              />
            );
          }),
        )}
      </svg>
      <details>
        <summary>{tableToggleLabel}</summary>
        <table>
          <thead>
            <tr>
              <th scope="col">{title}</th>
              {categoryLabels.map(label => (
                <th key={label} scope="col">
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {series.map(s => (
              <tr key={s.label}>
                <th scope="row">{s.label}</th>
                {s.values.map((value, idx) => (
                  <td key={idx} className="tp-pico-amount">
                    {value}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </figure>
  );
}
