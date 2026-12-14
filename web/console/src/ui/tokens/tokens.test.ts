import {readFileSync} from 'node:fs';
import path from 'node:path';
import {describe, expect, it} from 'vitest';
import {tpVar, TP_TOKENS} from './tokens';

const contract = JSON.parse(
  readFileSync(path.resolve(process.cwd(), 'src/ui/tokens/tds-tokens.contract.json'), 'utf8'),
) as {
  visual_identity_locked: boolean;
  wave_cutover: string;
  token_roles: Record<string, Array<Record<string, unknown>>>;
};

describe('Layer-1 token contract (tds-tokens.contract.json)', () => {
  it('keeps the visual identity unlocked with every locked value null', () => {
    expect(contract.visual_identity_locked).toBe(false);
    expect(contract.wave_cutover).toBe('W5B');
    for (const [group, tokens] of Object.entries(contract.token_roles)) {
      for (const token of tokens) {
        if ('locked_visual_value' in token) {
          expect(token.locked_visual_value, `${group}/${String(token.css_var)}`).toBeNull();
        }
        if ('locked_font_family' in token) {
          expect(token.locked_font_family, `${group}/${String(token.css_var)}`).toBeNull();
        }
      }
    }
  });

  it('ships the minimum role counts per DOC-13 §2.1', () => {
    expect(contract.token_roles.surface.length).toBeGreaterThanOrEqual(5);
    expect(contract.token_roles.text.length).toBeGreaterThanOrEqual(5);
    expect(contract.token_roles.border.length).toBeGreaterThanOrEqual(4);
    expect(contract.token_roles.action.length).toBeGreaterThanOrEqual(4);
    expect(contract.token_roles.status.length).toBeGreaterThanOrEqual(5);
    expect(contract.token_roles.spacing.length).toBeGreaterThanOrEqual(6);
    expect(contract.token_roles.radius.length).toBeGreaterThanOrEqual(5);
    expect(contract.token_roles.typography.length).toBeGreaterThanOrEqual(2);
    expect(contract.token_roles.z_index.length).toBeGreaterThanOrEqual(5);
  });

  it('exposes typed CSS variable helpers', () => {
    expect(tpVar(TP_TOKENS.textPrimary)).toBe('var(--tp-text-primary)');
  });
});
