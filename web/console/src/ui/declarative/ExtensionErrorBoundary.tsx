import {Component, type ErrorInfo, type ReactNode} from 'react';
import {translateRuntime} from '../../i18n/I18nProvider';
import {Banner} from '../primitives/index';

/**
 * Fault isolation for one SlotContribution (AC-104-03): render exceptions,
 * schema mismatches, and ui-data failures degrade to an isolated localized
 * Banner while WorkspaceShell and sibling slots keep working. The boundary
 * never echoes descriptor payloads, secret values, or raw error internals.
 */
export class ExtensionErrorBoundary extends Component<
  {children: ReactNode; resetKey?: string; onError?: (error: Error) => void},
  {hasError: boolean}
> {
  state = {hasError: false};

  static getDerivedStateFromError(): {hasError: boolean} {
    return {hasError: true};
  }

  componentDidCatch(error: Error, _info: ErrorInfo): void {
    this.props.onError?.(error);
  }

  componentDidUpdate(prevProps: {resetKey?: string}): void {
    if (prevProps.resetKey !== this.props.resetKey && this.state.hasError) {
      this.setState({hasError: false});
    }
  }

  render(): ReactNode {
    if (this.state.hasError) {
      return (
        <Banner tone="danger" title={translateRuntime('extensions.declarative.errorTitle')}>
          {translateRuntime('extensions.declarative.errorBody')}
        </Banner>
      );
    }
    return this.props.children;
  }
}
