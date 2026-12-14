import {cleanup, fireEvent, render, screen} from '@testing-library/react';
import {afterEach, describe, expect, it, vi} from 'vitest';
import {Badge, SegmentedControl, Stepper, Switch} from './canonical';
import {PermissionBoundary} from '../patterns/index';
import {I18nProvider} from '../../i18n/I18nProvider';

afterEach(() => cleanup());

describe('canonical TDS primitives', () => {
  it('Switch exposes role=switch with visible checked state', () => {
    const onChange = vi.fn();
    render(<Switch label="Air-gap mode" checked={false} onChange={onChange} />);
    const sw = screen.getByRole('switch', {name: 'Air-gap mode'});
    expect(sw).toHaveAttribute('aria-checked', 'false');
    fireEvent.click(sw);
    expect(onChange).toHaveBeenCalledWith(true);
  });

  it('SegmentedControl tracks the active option with radiogroup semantics', () => {
    const onChange = vi.fn();
    render(
      <SegmentedControl
        ariaLabel="Window"
        options={[
          {value: '1h', label: '1h'},
          {value: '24h', label: '24h'},
        ]}
        value="24h"
        onChange={onChange}
      />,
    );
    expect(screen.getByRole('radio', {name: '24h'})).toHaveAttribute('aria-checked', 'true');
    fireEvent.click(screen.getByRole('radio', {name: '1h'}));
    expect(onChange).toHaveBeenCalledWith('1h');
    // Roving tabindex: only the active option is in the tab order.
    expect(screen.getByRole('radio', {name: '24h'})).toHaveAttribute('tabindex', '0');
    expect(screen.getByRole('radio', {name: '1h'})).toHaveAttribute('tabindex', '-1');
  });

  it('SegmentedControl supports Arrow/Home/End keyboard navigation', () => {
    const onChange = vi.fn();
    render(
      <SegmentedControl
        ariaLabel="Window"
        options={[
          {value: '1h', label: '1h'},
          {value: '24h', label: '24h'},
          {value: '7d', label: '7d'},
        ]}
        value="1h"
        onChange={onChange}
      />,
    );
    fireEvent.keyDown(screen.getByRole('radio', {name: '1h'}), {key: 'ArrowRight'});
    expect(onChange).toHaveBeenCalledWith('24h');
    fireEvent.keyDown(screen.getByRole('radio', {name: '1h'}), {key: 'End'});
    expect(onChange).toHaveBeenCalledWith('7d');
    fireEvent.keyDown(screen.getByRole('radio', {name: '1h'}), {key: 'ArrowLeft'});
    expect(onChange).toHaveBeenCalledWith('7d');
  });

  it('Stepper marks the current step and disables upcoming steps', () => {
    const onStepClick = vi.fn();
    render(
      <Stepper
        ariaLabel="Setup steps"
        steps={[
          {id: 'a', label: 'Owner', status: 'complete'},
          {id: 'b', label: 'Connection', status: 'current'},
          {id: 'c', label: 'Review', status: 'upcoming'},
        ]}
        onStepClick={onStepClick}
      />,
    );
    expect(screen.getByRole('button', {name: /Connection/})).toHaveAttribute('aria-current', 'step');
    expect(screen.getByRole('button', {name: /Review/})).toBeDisabled();
    fireEvent.click(screen.getByRole('button', {name: /Owner/}));
    expect(onStepClick).toHaveBeenCalledWith(0);
  });

  it('Badge renders strictly numeric counts with max clamp', () => {
    render(<Badge count={42} />);
    expect(screen.getByText('42')).toBeInTheDocument();
    cleanup();
    render(<Badge count={1500} max={999} />);
    expect(screen.getByText('999+')).toBeInTheDocument();
  });

  it('PermissionBoundary never renders children or counters when denied', () => {
    render(
      <I18nProvider>
        <PermissionBoundary hasPermission={false}>
          <span>0 items</span>
        </PermissionBoundary>
      </I18nProvider>,
    );
    expect(screen.queryByText('0 items')).not.toBeInTheDocument();
    expect(screen.getByText('Access restricted')).toBeInTheDocument();
  });
});
