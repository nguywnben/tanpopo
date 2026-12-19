// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

import {render, screen, waitFor} from '@testing-library/react';
import {describe, expect, it, vi} from 'vitest';
import {I18nProvider} from '../../i18n/I18nProvider';
import {FederationSection} from './FederationSection';

vi.mock('./federationClient', () => ({
  listIdentityProviders: vi.fn(async () => [
    {id: 'idp_1', protocol_kind: 'SAML_2_0', slug: 'okta', display_name: 'Okta', handshake_verified: true, version: 2},
  ]),
  listScimTokens: vi.fn(async () => []),
  listWifTrustPolicies: vi.fn(async () => []),
  createIdentityProvider: vi.fn(async () => ({})),
  deleteIdentityProvider: vi.fn(async () => undefined),
  createScimToken: vi.fn(async () => ({token: 'scim_tp_secret'})),
  revokeScimToken: vi.fn(async () => undefined),
  rotateScimToken: vi.fn(async () => ({token: 'scim_tp_rotated'})),
  createWifTrustPolicy: vi.fn(async () => ({})),
  updateWifTrustPolicy: vi.fn(async () => ({})),
  testIdentityProvider: vi.fn(async () => ({handshake_verified: true})),
  validatePolicyExpression: vi.fn(async () => ({valid: true, referenced_fields: ['target.region']})),
}));

describe('FederationSection (TP-IMP-0060)', () => {
  it('renders IdP list with handshake state and ABAC preview', async () => {
    render(
      <I18nProvider>
        <FederationSection projectId="prj_1" environmentId="env_1" roles={['ORG_OWNER']} />
      </I18nProvider>,
    );
    await waitFor(() => {
      expect(screen.getByText('Okta')).toBeInTheDocument();
    });
    expect(screen.getByText(/Handshake verified/)).toBeInTheDocument();
    expect(screen.getByText(/SCIM provisioning/)).toBeInTheDocument();
    expect(screen.getByText(/Workload identity \(WIF\)/)).toBeInTheDocument();
    expect(screen.getByText(/Policy-as-code preview/)).toBeInTheDocument();
  });
});
