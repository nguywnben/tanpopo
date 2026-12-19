# IAM break-glass runbook (TP-IMP-0059 interim)

Status: interim measure until the frozen OpenAPI contract gains
`POST /admin/v1/auth/password` (password rotation) — tracked follow-up.
Until then, must-rotate principals are confined by the session gate to
remediation paths, and password rotation cannot be completed via the API.

## Symptoms

- Login succeeds but every non-remediation API call returns
  `403 password_rotation_required` (or the console holds the user on the
  rotation interstitial).
- A principal who lost all MFA factors cannot step up, and therefore
  cannot enroll replacements or revoke the lost factor (by design — the
  same fence that blocks password-only takeover).

## Break-glass procedure (operator with DB access)

1. Confirm the recovery is legitimate out-of-band (identity proofing per
   org policy). Record the incident ticket ID.
2. Rotate the password out-of-band and clear the rotation flag:

   ```sql
   -- via psql (PG) or sqlite3 (SQLite), maintenance window only
   -- PG: password_must_rotate is BOOLEAN (use FALSE); SQLite: INTEGER (use 0).
   UPDATE principals
   SET password_argon2id = '<argon2id hash>', password_must_rotate = FALSE,
       updated_at_ms = <now_ms>, version = version + 1
   WHERE id = '<principal_id>';
   ```

   Generate the hash with the same Argon2id parameters the server uses
   (`tanpopo` CLI / auth service defaults); a mismatched hash fails login.
3. If MFA factors are lost (not merely unproven): revoke them so the
   principal re-enrolls as first-ever enrollment:

   ```sql
   UPDATE mfa_enrollments SET revoked_at_ms = <now_ms>
   WHERE principal_id = '<principal_id>' AND revoked_at_ms IS NULL;
   ```

   Existing sessions are not auto-revoked by these statements; revoke
   them explicitly if compromise is suspected:

   ```sql
   UPDATE admin_sessions SET revoked_at_ms = <now_ms>
   WHERE principal_id = '<principal_id>' AND revoked_at_ms IS NULL;
   ```
4. Ask the principal to sign in fresh (new password, then complete MFA
   enrollment/verify). Verify with `GET /admin/v1/auth/session` showing
   `password_rotation_required=false`.
5. File the incident note (who approved, ticket, principals touched)
   alongside the change record. Never rotate the break-glass operator's
   own credentials with this procedure.

## Notes

- Column names above follow the current schema (`principals`,
  `mfa_enrollments`, `admin_sessions`); verify against the deployed
  migration level before use.
- This procedure is intentionally manual and audited. The permanent fix
  is the contract amendment adding the password-rotation (and session
  management) endpoints.
