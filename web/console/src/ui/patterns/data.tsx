import {useState, type ReactNode} from 'react';
import {useI18n} from '../../i18n/I18nProvider';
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
  const {t} = useI18n();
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
              <span className="tp-trace-duration">{stage.durationMs} {t('common.msUnit')}</span>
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

export interface DiffLine {
  kind: 'context' | 'removed' | 'added';
  text: string;
}

const DIFF_MAX_CHARS = 20000;
const DIFF_MAX_LINES = 400;

function capPayload(text: string): {lines: string[]; truncated: boolean} {
  const sliced = text.length > DIFF_MAX_CHARS ? text.slice(0, DIFF_MAX_CHARS) : text;
  const lines = sliced.split('\n');
  return {
    lines: lines.slice(0, DIFF_MAX_LINES),
    truncated: sliced.length !== text.length || lines.length > DIFF_MAX_LINES,
  };
}

/**
 * Line diff via LCS over capped payloads (bounded cost: at most
 * 400x400 cells). Oversized payloads are truncated for display and
 * reported via `truncated` so callers can surface an overflow notice.
 */
export function diffLines(before: string, after: string): {
  beforeLines: DiffLine[];
  afterLines: DiffLine[];
  truncated: boolean;
} {
  const a = capPayload(before);
  const b = capPayload(after);
  const truncated = a.truncated || b.truncated;
  const n = a.lines.length;
  const m = b.lines.length;
  const dp: number[][] = Array.from({length: n + 1}, () => new Array<number>(m + 1).fill(0));
  for (let i = n - 1; i >= 0; i -= 1) {
    for (let j = m - 1; j >= 0; j -= 1) {
      dp[i][j] = a.lines[i] === b.lines[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  const beforeLines: DiffLine[] = [];
  const afterLines: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (a.lines[i] === b.lines[j]) {
      beforeLines.push({kind: 'context', text: a.lines[i]});
      afterLines.push({kind: 'context', text: b.lines[j]});
      i += 1;
      j += 1;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      beforeLines.push({kind: 'removed', text: a.lines[i]});
      i += 1;
    } else {
      afterLines.push({kind: 'added', text: b.lines[j]});
      j += 1;
    }
  }
  while (i < n) {
    beforeLines.push({kind: 'removed', text: a.lines[i]});
    i += 1;
  }
  while (j < m) {
    afterLines.push({kind: 'added', text: b.lines[j]});
    j += 1;
  }
  return {beforeLines, afterLines, truncated};
}

function renderPane(lines: DiffLine[]): string {
  return lines
    .map(line => `${line.kind === 'removed' ? '-' : line.kind === 'added' ? '+' : ' '}${line.text}`)
    .join('\n');
}

/** Side-by-side (stacked at 320px) line diff viewer (DOC-13 §3.2). */
export function WhatIfDiffViewer({
  before,
  after,
  beforeLabel,
  afterLabel,
  overflowLabel,
}: {
  before: string;
  after: string;
  beforeLabel: string;
  afterLabel: string;
  overflowLabel?: string;
}) {
  const {beforeLines, afterLines, truncated} = diffLines(before, after);
  return (
    <div>
      <div className="tp-diff-viewer">
        <section className="tp-diff-pane" aria-label={beforeLabel}>
          <h3>{beforeLabel}</h3>
          <pre className="tp-pico-amount">{escapeInvisibleCharacters(renderPane(beforeLines))}</pre>
        </section>
        <section className="tp-diff-pane" aria-label={afterLabel}>
          <h3>{afterLabel}</h3>
          <pre className="tp-pico-amount">{escapeInvisibleCharacters(renderPane(afterLines))}</pre>
        </section>
      </div>
      {truncated && overflowLabel ? <p className="tp-muted">{overflowLabel}</p> : null}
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
  const max = series.reduce(
    (acc, s) => s.values.reduce((m, v) => (Number.isFinite(v) ? Math.max(m, Math.abs(v)) : m), acc),
    1,
  );
  const width = 640;
  const height = 180;
  const barWidth = series.length > 0 ? width / Math.max(1, categoryLabels.length * series.length) : 0;
  return (
    <figure>
      <figcaption>{title}</figcaption>
      <svg className="tp-chart-svg" viewBox={`0 0 ${width} ${height}`} role="img" aria-label={title} preserveAspectRatio="none">
        {series.map((s, si) =>
          s.values.map((value, ci) => {
            const h = Number.isFinite(value) ? (Math.abs(value) / max) * (height - 16) : 0;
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
