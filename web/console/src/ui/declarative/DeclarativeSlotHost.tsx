import {useCallback, useEffect, useState} from 'react';
import './declarative.css';
import {useI18n} from '../../i18n/I18nProvider';
import {Button} from '../primitives/index';
import {ExtensionErrorBoundary} from './ExtensionErrorBoundary';
import {SemanticNodeRenderer} from './SemanticNodeRenderer';
import {setBinding} from './jsonPathBinding';
import type {ActionDescriptor, DeclarativeActionRequest, SemanticNode, SlotContribution} from './types';
import {validateContributionForRender} from './validate';

export interface DeclarativeSlotHostProps {
  contribution: SlotContribution;
  /** Declared actions of the owning descriptor (confirm labels, submit). */
  actions?: ActionDescriptor[];
  /** ui-data payload bound by the contribution's data source. */
  data?: Record<string, unknown>;
  /** Change to reset form/secret state (descriptor SHA or fetch epoch). */
  resetKey?: string;
  hasPermission?: (permission: string) => boolean;
  onAction?: (request: DeclarativeActionRequest) => void | Promise<void>;
  disabled?: boolean;
}

function cloneData(data: Record<string, unknown> | undefined): Record<string, unknown> {
  if (!data) return {};
  return JSON.parse(JSON.stringify(data)) as Record<string, unknown>;
}

interface SlotBodyProps extends DeclarativeSlotHostProps {
  values: Record<string, unknown>;
  secrets: Record<string, string>;
  onValueChange: (node: SemanticNode, value: unknown) => void;
  onSecretChange: (slotName: string, value: string) => void;
  onDispatch: (actionId: string) => void;
  confirmLabelFor: (actionId: string) => string | undefined;
}

/** Validates defensively, then renders nodes. Runs INSIDE the boundary. */
function SlotBody(props: SlotBodyProps) {
  const {t} = useI18n();
  const {contribution, values, secrets} = props;
  validateContributionForRender(contribution);
  return (
    <div className="tp-declarative-slot-body" aria-disabled={props.disabled || undefined}>
      {contribution.subtitle_i18n_key ? (
        <p className="tp-declarative-slot-subtitle">{t(contribution.subtitle_i18n_key)}</p>
      ) : null}
      {contribution.root_nodes.map(node => (
        <SemanticNodeRenderer
          key={node.id}
          node={node}
          data={values}
          secrets={secrets}
          onValueChange={props.onValueChange}
          onSecretChange={props.onSecretChange}
          onAction={props.onDispatch}
          hasPermission={props.hasPermission}
          confirmLabelFor={props.confirmLabelFor}
        />
      ))}
      {contribution.submit_action_id ? (
        <div className="tp-declarative-slot-footer">
          <Button
            variant="primary"
            disabled={props.disabled}
            onClick={() => props.onDispatch(contribution.submit_action_id as string)}
          >
            {t('extensions.declarative.submit')}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/**
 * Mounts one SlotContribution inside <ExtensionErrorBoundary>: binds form
 * state from ui-data, keeps secret_slot values on a separate write-only
 * channel, and dispatches only declared actions.
 */
export function DeclarativeSlotHost(props: DeclarativeSlotHostProps) {
  const {t} = useI18n();
  const {contribution, actions = []} = props;
  const [values, setValues] = useState<Record<string, unknown>>(() => cloneData(props.data));
  const [secrets, setSecrets] = useState<Record<string, string>>({});

  useEffect(() => {
    setValues(cloneData(props.data));
    setSecrets({});
    // resetKey (not every data identity) drives the reset epoch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.resetKey]);

  const confirmLabelFor = useCallback(
    (actionId: string) => {
      const action = actions.find(candidate => candidate.action_id === actionId);
      return action?.confirm_dialog_i18n_key ? t(action.confirm_dialog_i18n_key) : undefined;
    },
    [actions, t],
  );

  const dispatch = useCallback(
    (actionId: string) => {
      void props.onAction?.({
        actionId,
        contributionId: contribution.contribution_id,
        values: cloneData(values),
        secrets: {...secrets},
      });
    },
    [contribution.contribution_id, props.onAction, secrets, values],
  );

  const handleValueChange = useCallback((node: SemanticNode, value: unknown) => {
    if (!node.bind_path) return;
    setValues(previous => setBinding(previous, node.bind_path as string, value) as Record<string, unknown>);
  }, []);

  const handleSecretChange = useCallback((slotName: string, value: string) => {
    if (!slotName) return;
    setSecrets(previous => ({...previous, [slotName]: value}));
  }, []);

  return (
    <section className="tp-declarative-slot" aria-label={t(contribution.title_i18n_key)} data-slot={contribution.slot}>
      <ExtensionErrorBoundary resetKey={props.resetKey}>
        <SlotBody
          {...props}
          values={values}
          secrets={secrets}
          onValueChange={handleValueChange}
          onSecretChange={handleSecretChange}
          onDispatch={dispatch}
          confirmLabelFor={confirmLabelFor}
        />
      </ExtensionErrorBoundary>
    </section>
  );
}
