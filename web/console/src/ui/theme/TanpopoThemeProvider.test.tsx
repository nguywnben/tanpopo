import {cleanup, fireEvent, render, screen} from '@testing-library/react';
import {afterEach, beforeEach, describe, expect, it} from 'vitest';
import {TanpopoThemeProvider} from './TanpopoThemeProvider';
import {useThemeMode} from './useThemeMode';
import {saveStoredDensity} from './density';

function Probe() {
  const {mode, resolvedTheme, density, setMode, setDensity} = useThemeMode();
  return (
    <div>
      <span data-testid="mode">{mode}</span>
      <span data-testid="resolved">{resolvedTheme}</span>
      <span data-testid="density">{density}</span>
      <button type="button" onClick={() => setMode('system')}>
        Use system
      </button>
      <button type="button" onClick={() => setDensity('compact')}>
        Use compact
      </button>
    </div>
  );
}

describe('TanpopoThemeProvider system mode and density', () => {
  afterEach(() => cleanup());

  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.removeAttribute('data-tp-density');
    document.documentElement.removeAttribute('data-tp-theme');
  });

  it('resolves system mode through prefers-color-scheme and stamps density', () => {
    render(
      <TanpopoThemeProvider>
        <Probe />
      </TanpopoThemeProvider>,
    );
    fireEvent.click(screen.getByRole('button', {name: 'Use system'}));
    expect(screen.getByTestId('mode')).toHaveTextContent('system');
    // jsdom matchMedia stub reports light.
    expect(screen.getByTestId('resolved')).toHaveTextContent('light');
    expect(document.documentElement.dataset.tpTheme).toBe('light');

    fireEvent.click(screen.getByRole('button', {name: 'Use compact'}));
    expect(screen.getByTestId('density')).toHaveTextContent('compact');
    expect(document.documentElement.dataset.tpDensity).toBe('compact');
    expect(window.localStorage.getItem('tanpopo-console-density')).toBe('compact');
  });

  it('loads a stored compact density on mount', () => {
    saveStoredDensity('compact');
    render(
      <TanpopoThemeProvider>
        <Probe />
      </TanpopoThemeProvider>,
    );
    expect(screen.getByTestId('density')).toHaveTextContent('compact');
  });
});
