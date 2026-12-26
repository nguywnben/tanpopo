/**
 * Transitional Astryx backing adapter (Waves W0..W5 only).
 *
 * This is the sole module family permitted to import `@astryxdesign/*`.
 * TDS primitives (Layer 3) consume the backing implementation exclusively
 * through these re-exports so the Wave W5B native swap touches only this
 * directory (DOC-13 §4.1, ADR-CAND-15).
 */
export {AlertDialog} from '@astryxdesign/core/AlertDialog';
export {Badge} from '@astryxdesign/core/Badge';
export {Banner} from '@astryxdesign/core/Banner';
export {Button} from '@astryxdesign/core/Button';
export {CheckboxInput} from '@astryxdesign/core/CheckboxInput';
export {CodeBlock} from '@astryxdesign/core/CodeBlock';
export {CommandPalette} from '@astryxdesign/core/CommandPalette';
export type {DropdownMenuOption} from '@astryxdesign/core/DropdownMenu';
export {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
export {Drawer, DrawerHeader} from '@astryxdesign/core/Drawer';
export {EmptyState} from '@astryxdesign/core/EmptyState';
export {IconButton} from '@astryxdesign/core/IconButton';
export {InputGroup} from '@astryxdesign/core/InputGroup';
export {Kbd} from '@astryxdesign/core/Kbd';
export {Layout, LayoutContent, LayoutFooter} from '@astryxdesign/core/Layout';
export {MetadataList, MetadataListItem} from '@astryxdesign/core/MetadataList';
export {MoreMenu} from '@astryxdesign/core/MoreMenu';
export {MultiSelector} from '@astryxdesign/core/MultiSelector';
export type {
  MultiSelectorOptionData,
  MultiSelectorOptionType,
  MultiSelectorPresentation,
  MultiSelectorSize,
} from '@astryxdesign/core/MultiSelector';
export {Popover} from '@astryxdesign/core/Popover';
export {Selector} from '@astryxdesign/core/Selector';
export type {
  SelectorOptionData,
  SelectorOptionType,
  SelectorPresentation,
  SelectorSize,
} from '@astryxdesign/core/Selector';
export {Skeleton} from '@astryxdesign/core/Skeleton';
export {Tab, TabList} from '@astryxdesign/core/TabList';
export {TextArea} from '@astryxdesign/core/TextArea';
export {TextInput} from '@astryxdesign/core/TextInput';
export type {TextInputType} from '@astryxdesign/core/TextInput';
export {Typeahead, TypeaheadItem, createStaticSource} from '@astryxdesign/core/Typeahead';
export type {SearchableItem, SearchSource} from '@astryxdesign/core/Typeahead';
