import {cleanup, fireEvent, render, screen} from '@testing-library/react';
import {afterEach, describe, expect, it, vi} from 'vitest';
import {I18nProvider} from '../i18n/I18nProvider';
import {LifecycleConflictDialog} from './LifecycleConflictDialog';

function wrap(ui: React.ReactNode) {
  return render(<I18nProvider>{ui}</I18nProvider>);
}

describe('PG-004 LifecycleConflictDialog', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('renders draft vs latest side by side on optimistic conflict', () => {
    wrap(
      <LifecycleConflictDialog
        open
        onClose={() => undefined}
        draft={{action: 'disable', version: 3}}
        current={{id: 'mdl_1', version: 4, state: 'ACTIVE'}}
      />,
    );
    expect(screen.getByText('Resource changed')).toBeInTheDocument();
    expect(screen.getByText('Your draft')).toBeInTheDocument();
    expect(screen.getByText('Latest server version')).toBeInTheDocument();
    expect(screen.getByText(/"version": 3/)).toBeInTheDocument();
    expect(screen.getByText(/"version": 4/)).toBeInTheDocument();
  });

  it('renders blocked message without a diff when no current resource exists', () => {
    wrap(
      <LifecycleConflictDialog
        open
        onClose={() => undefined}
        draft={{id: 'bgt_1', action: 'delete'}}
        current={null}
        blockedMessage="Budget cannot be deleted while holds remain."
      />,
    );
    expect(screen.getByText('Budget cannot be deleted while holds remain.')).toBeInTheDocument();
    expect(screen.queryByText('Your draft')).toBeNull();
  });

  it('renders blast-radius ids for resource-in-use conflicts and fires reload', () => {
    const onReload = vi.fn();
    wrap(
      <LifecycleConflictDialog
        open
        onClose={() => undefined}
        onReload={onReload}
        inUseIds={['route-alpha', 'route-beta']}
      />,
    );
    expect(screen.getByText('Resource in use')).toBeInTheDocument();
    expect(screen.getByText(/route-alpha, route-beta/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', {name: /^Refresh$/i}));
    expect(onReload).toHaveBeenCalledTimes(1);
  });
});
