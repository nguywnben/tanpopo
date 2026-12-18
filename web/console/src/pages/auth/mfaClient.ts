import {api, apiError} from '../../api/client';

// Local MFA client helpers (FEAT-060): TOTP/recovery enrollment + step-up and
// WebAuthn passkey ceremonies against the frozen /auth/mfa/* surface.
// Session cookie + CSRF are handled by the shared api client middleware.

export type MfaEnrollment = {
  id: string;
  principal_id?: string;
  factor_kind: string;
  label?: string;
  verified?: boolean;
  credential_id?: string;
  created_at_ms?: number;
};

export type TotpStart = {
  enrollment_id: string;
  factor_kind: string;
  secret_base32: string;
  otpauth_uri: string;
  label?: string;
};

export type RecoveryIssue = {
  enrollment_id: string;
  factor_kind: string;
  codes: string[];
};

export type StepUpResult = {
  step_up_token: string;
  step_up_expires_at_ms: number;
  session_id?: string;
};

function b64urlDecode(value: string): Uint8Array {
  const base64 = value.replace(/-/g, '+').replace(/_/g, '/');
  const padded = base64 + '='.repeat((4 - (base64.length % 4)) % 4);
  const binary = atob(padded);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

function b64urlEncode(bytes: Uint8Array): string {
  let binary = '';
  for (let i = 0; i < bytes.length; i += 1) binary += String.fromCharCode(bytes[i]);
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export async function listMfaEnrollments(): Promise<MfaEnrollment[]> {
  const result = await api.GET('/admin/v1/auth/mfa/enrollments');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return ((result.data as {enrollments?: MfaEnrollment[]}).enrollments ?? []) as MfaEnrollment[];
}

export async function enrollTotp(label?: string): Promise<TotpStart> {
  const result = await api.POST('/admin/v1/auth/mfa/enroll', {
    body: {factor_kind: 'TOTP_SHA1', ...(label ? {label} : {})},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as TotpStart;
}

export async function enrollRecoveryCodes(): Promise<RecoveryIssue> {
  const result = await api.POST('/admin/v1/auth/mfa/enroll', {
    body: {factor_kind: 'RECOVERY_CODE_SET'},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as RecoveryIssue;
}

export async function verifyMfaCode(factorKind: 'TOTP_SHA1' | 'RECOVERY_CODE_SET', code: string): Promise<StepUpResult> {
  const result = await api.POST('/admin/v1/auth/mfa/verify', {
    body: {factor_kind: factorKind, code},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as StepUpResult;
}

export async function revokeMfaEnrollment(enrollmentId: string): Promise<void> {
  const result = await api.DELETE('/admin/v1/auth/mfa/enrollments/{enrollmentId}', {
    params: {path: {enrollmentId}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

type WebAuthnOptionsShape = {
  challenge: string;
  rp?: {id?: string; name?: string};
  rpId?: string;
  user?: {id?: string; name?: string; displayName?: string};
  pubKeyCredParams?: {type: string; alg: number}[];
  authenticatorSelection?: Record<string, unknown>;
  excludeCredentials?: {type: string; id: string}[];
  allowCredentials?: {type: string; id: string}[];
  userVerification?: string;
};

async function fetchWebAuthnOptions(path: '/admin/v1/auth/mfa/webauthn/register/options' | '/admin/v1/auth/mfa/webauthn/assert/options'): Promise<WebAuthnOptionsShape> {
  const result = path.endsWith('register/options')
    ? await api.POST('/admin/v1/auth/mfa/webauthn/register/options')
    : await api.POST('/admin/v1/auth/mfa/webauthn/assert/options');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as WebAuthnOptionsShape;
}

export async function registerPasskey(label?: string): Promise<MfaEnrollment> {
  if (typeof navigator === 'undefined' || !navigator.credentials?.create) {
    throw new Error('WebAuthn is not available in this browser.');
  }
  const options = await fetchWebAuthnOptions('/admin/v1/auth/mfa/webauthn/register/options');
  const credential = await navigator.credentials.create({
    publicKey: {
      challenge: b64urlDecode(options.challenge) as BufferSource,
      rp: {id: options.rp?.id ?? options.rpId ?? window.location.hostname, name: options.rp?.name ?? 'Tanpopo'},
      user: {
        id: b64urlDecode(options.user?.id ?? '') as BufferSource,
        name: options.user?.name ?? '',
        displayName: options.user?.displayName ?? options.user?.name ?? '',
      },
      pubKeyCredParams: (options.pubKeyCredParams ?? [{type: 'public-key', alg: -7}]).map(p => ({type: p.type as PublicKeyCredentialType, alg: p.alg})),
      authenticatorSelection: (options.authenticatorSelection ?? {userVerification: 'required'}) as AuthenticatorSelectionCriteria,
      excludeCredentials: (options.excludeCredentials ?? []).map(item => ({
        type: item.type as PublicKeyCredentialType,
        id: b64urlDecode(item.id) as BufferSource,
      })),
      attestation: 'direct',
    },
  });
  if (!credential) throw new Error('WebAuthn registration was cancelled.');
  const response = (credential as unknown as {response: AuthenticatorAttestationResponse}).response;
  const result = await api.POST('/admin/v1/auth/mfa/webauthn/register/verify', {
    body: {
      ...(label ? {label} : {}),
      attestation_object: b64urlEncode(new Uint8Array(response.attestationObject)),
      client_data_json: b64urlEncode(new Uint8Array(response.clientDataJSON)),
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as MfaEnrollment;
}

export async function assertPasskey(): Promise<StepUpResult> {
  if (typeof navigator === 'undefined' || !navigator.credentials?.get) {
    throw new Error('WebAuthn is not available in this browser.');
  }
  const options = await fetchWebAuthnOptions('/admin/v1/auth/mfa/webauthn/assert/options');
  const credential = await navigator.credentials.get({
    publicKey: {
      challenge: b64urlDecode(options.challenge) as BufferSource,
      rpId: options.rpId ?? window.location.hostname,
      allowCredentials: (options.allowCredentials ?? []).map(item => ({
        type: item.type as PublicKeyCredentialType,
        id: b64urlDecode(item.id) as BufferSource,
      })),
      userVerification: (options.userVerification ?? 'required') as UserVerificationRequirement,
    },
  });
  if (!credential) throw new Error('WebAuthn assertion was cancelled.');
  const response = (credential as unknown as {response: AuthenticatorAssertionResponse}).response;
  const result = await api.POST('/admin/v1/auth/mfa/webauthn/assert/verify', {
    body: {
      credential_id: b64urlEncode(new Uint8Array((credential as unknown as {rawId: ArrayBuffer}).rawId)),
      authenticator_data: b64urlEncode(new Uint8Array(response.authenticatorData)),
      client_data_json: b64urlEncode(new Uint8Array(response.clientDataJSON)),
      signature: b64urlEncode(new Uint8Array(response.signature)),
      ...(response.userHandle ? {user_handle: b64urlEncode(new Uint8Array(response.userHandle))} : {}),
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as unknown as StepUpResult;
}
