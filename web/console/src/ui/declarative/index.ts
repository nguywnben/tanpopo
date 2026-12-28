// Layer 5: host-rendered declarative extension UI engine (DOC-13 §6).
// Imports Layers 1–4 only — zero @astryxdesign/*, zero eval, zero
// dangerouslySetInnerHTML, zero <iframe> (check-tds-boundaries gate).
export {DeclarativeSlotHost, type DeclarativeSlotHostProps} from './DeclarativeSlotHost';
export {ExtensionErrorBoundary} from './ExtensionErrorBoundary';
export {SemanticNodeRenderer, type SemanticNodeRendererProps} from './SemanticNodeRenderer';
export {bindPath, evaluateVisibility, isValidRestrictedPath, parseRestrictedPath, setBinding} from './jsonPathBinding';
export {copySanitizedScalar, isInternalConsolePath, navigateInternal} from './hostActions';
export {
  fetchExtensionUiData,
  invokeExtensionUiAction,
  listDeclarativeUiDescriptors,
  type DeclarativeDescriptorEnvelope,
} from './extensionClient';
export {validateContributionForRender} from './validate';
export {
  NODE_TYPES,
  SLOT_KINDS,
  type ActionDescriptor,
  type DeclarativeActionRequest,
  type DeclarativeDescriptor,
  type SemanticNode,
  type SemanticNodeType,
  type SlotContribution,
  type SlotKind,
} from './types';
