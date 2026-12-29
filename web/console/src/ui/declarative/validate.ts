// Defensive render-time re-validation (DOC-13 §6.1: the host re-checks at
// Admin render time). The Go engine is authoritative; this mirror ensures
// a malformed or hostile descriptor can never reach a renderer primitive.
// Failures throw a generic error caught by <ExtensionErrorBoundary>; the
// message never echoes descriptor payload contents.

import {isValidRestrictedPath} from './jsonPathBinding';
import {NODE_TYPES, SLOT_KINDS, type SemanticNode, type SlotContribution} from './types';

const MAX_NODES_PER_CONTRIBUTION = 256;
const MAX_SECTION_DEPTH = 4;
const ZERO_CODE_NEEDLES = ['<script', '<iframe', '<embed', '<object', '<style', 'javascript:', 'data:text/html'];

function assertNoZeroCode(value: unknown): void {
  if (typeof value === 'string') {
    const lower = value.toLowerCase();
    for (const needle of ZERO_CODE_NEEDLES) {
      if (lower.includes(needle)) {
        throw new Error('invalid_declarative_ui_schema: forbidden markup or URI in descriptor');
      }
    }
    if (lower.startsWith('http://') || lower.startsWith('https://')) {
      throw new Error('invalid_declarative_ui_schema: external URL in descriptor');
    }
    return;
  }
  if (Array.isArray(value)) {
    value.forEach(assertNoZeroCode);
    return;
  }
  if (value !== null && typeof value === 'object') {
    Object.values(value as Record<string, unknown>).forEach(assertNoZeroCode);
  }
}

function validateNode(node: SemanticNode, sectionDepth: number, state: {count: number; ids: Set<string>}): void {
  state.count += 1;
  if (state.count > MAX_NODES_PER_CONTRIBUTION) {
    throw new Error('invalid_declarative_ui_schema: too many semantic nodes');
  }
  if (!NODE_TYPES.includes(node.node_type)) {
    throw new Error('invalid_declarative_ui_schema: unknown semantic node type');
  }
  if (!node.id || state.ids.has(node.id)) {
    throw new Error('invalid_declarative_ui_schema: missing or duplicate node id');
  }
  state.ids.add(node.id);
  if (node.bind_path !== undefined && !isValidRestrictedPath(node.bind_path)) {
    throw new Error('invalid_declarative_ui_schema: invalid bind_path');
  }
  if (node.rows_bind_path !== undefined && !isValidRestrictedPath(node.rows_bind_path)) {
    throw new Error('invalid_declarative_ui_schema: invalid rows_bind_path');
  }
  if (node.series_bind_path !== undefined && !isValidRestrictedPath(node.series_bind_path)) {
    throw new Error('invalid_declarative_ui_schema: invalid series_bind_path');
  }
  for (const column of [...(node.items ?? []), ...(node.columns ?? [])]) {
    if (!isValidRestrictedPath(column.bind_path)) {
      throw new Error('invalid_declarative_ui_schema: invalid column bind_path');
    }
  }
  for (const stat of node.stats ?? []) {
    if (!isValidRestrictedPath(stat.bind_path)) {
      throw new Error('invalid_declarative_ui_schema: invalid stat bind_path');
    }
  }
  if (node.visible_when && !isValidRestrictedPath(node.visible_when.bind_path)) {
    throw new Error('invalid_declarative_ui_schema: invalid visible_when bind_path');
  }
  if (node.node_type === 'section') {
    if (sectionDepth + 1 > MAX_SECTION_DEPTH) {
      throw new Error('invalid_declarative_ui_schema: section nesting too deep');
    }
    for (const child of node.children ?? []) {
      validateNode(child, sectionDepth + 1, state);
    }
    return;
  }
  if (node.node_type === 'field.secret_slot') {
    if (node.write_only !== true || !node['x-tanpopo-secret-slot'] || node.bind_path !== undefined) {
      throw new Error('invalid_declarative_ui_schema: secret_slot must be write-only and unbound');
    }
  }
  if (node.node_type === 'chart' && node.accessible_table_fallback !== true) {
    throw new Error('invalid_declarative_ui_schema: chart requires accessible_table_fallback');
  }
  if (node.node_type === 'field.code' && node.max_bytes !== undefined && node.max_bytes > 65536) {
    throw new Error('invalid_declarative_ui_schema: field.code exceeds maximum size');
  }
  if (node.node_type === 'field.text' && node.max_length !== undefined && node.max_length > 16384) {
    throw new Error('invalid_declarative_ui_schema: field.text exceeds maximum length');
  }
}

/** Throws when the contribution must not be rendered. */
export function validateContributionForRender(contribution: SlotContribution): void {
  assertNoZeroCode(contribution);
  if (!(SLOT_KINDS as readonly string[]).includes(contribution.slot)) {
    throw new Error('invalid_declarative_ui_schema: unknown slot');
  }
  if (!Array.isArray(contribution.root_nodes) || contribution.root_nodes.length === 0) {
    throw new Error('invalid_declarative_ui_schema: contribution has no nodes');
  }
  const state = {count: 0, ids: new Set<string>()};
  for (const node of contribution.root_nodes) {
    validateNode(node, 0, state);
  }
}
