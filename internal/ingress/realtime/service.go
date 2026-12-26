// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

// CreateRequest is POST /v1/realtime/sessions input.
type CreateRequest struct {
	Mode                    string
	Model                   string
	ConnectTokenTTLMs       int64 // 0 = default 60s; bounds handshake only
	MaxSessionDurationMs    int64
	Instructions            string // locked at admission (governed); must be provider-lockable in direct mode
	Tools                   []string
	AcceptCeilingSettlement bool // caller accepts SESSION_ESCROW ceiling settlement for direct sessions
}

// CreatedSession is the create response before redemption.
type CreatedSession struct {
	Session                  *SessionRecord
	ConnectToken             string // governed handshake token (single-use); empty in direct mode
	ClientSecret             string // provider ephemeral secret (direct mode only)
	ClientSecretExpiresAtSec int64
	TokenExpiresAtMs         int64
}

// Service owns the realtime_sessions LC-08 lifecycle over the same
// dual-engine DB as the ledger. HMACKey signs single-use connect and
// resume handshake nonces (resume_ticket_hmac column stores the
// SHA-256 HMAC hex, never the token itself).
type Service struct {
	DB       *sql.DB
	Dialect  port.Dialect
	Ledger   *ledger.Service
	Pricer   Pricer
	Caps     CapabilityResolver
	Policy   PolicyResolver
	Broker   DirectTokenBroker
	HMACKey  []byte
	Registry *ActiveStreamRegistry
	NowMs    func() int64
	MintID   func(prefix string) (string, error)
	// MintToken mints opaque single-use handshake/resume tokens.
	MintToken func() (string, error)
}

func NewService(svc Service) (*Service, error) {
	if svc.DB == nil || svc.Ledger == nil {
		return nil, fmt.Errorf("%w: DB and Ledger are required", ErrInvalidInput)
	}
	if svc.Pricer == nil || svc.Caps == nil || svc.Policy == nil {
		return nil, fmt.Errorf("%w: Pricer, CapabilityResolver and PolicyResolver are required", ErrInvalidInput)
	}
	if len(svc.HMACKey) < 16 {
		return nil, fmt.Errorf("%w: HMACKey of at least 16 bytes is required", ErrInvalidInput)
	}
	if svc.Dialect == "" {
		svc.Dialect = port.DetectDialect(context.Background(), svc.DB)
	}
	if svc.NowMs == nil {
		svc.NowMs = func() int64 { return time.Now().UnixMilli() }
	}
	if svc.Registry == nil {
		svc.Registry = NewActiveStreamRegistry()
	}
	if svc.MintID == nil {
		svc.MintID = idgen.New
	}
	if svc.MintToken == nil {
		svc.MintToken = func() (string, error) {
			var b [32]byte
			if _, err := rand.Read(b[:]); err != nil {
				return "", err
			}
			return hex.EncodeToString(b[:]), nil
		}
	}
	return &svc, nil
}

func (s *Service) now() int64 { return s.NowMs() }

func (s *Service) withOrgTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("realtime: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect(), orgID); err != nil {
		return fmt.Errorf("realtime: set org RLS context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("realtime: commit tx: %w", err)
	}
	return nil
}

func (s *Service) dialect() port.Dialect {
	if s.Dialect == "" {
		return port.DialectSQLite
	}
	return s.Dialect
}

func (s *Service) q(text string) string { return port.Rebind(s.dialect(), text) }

func (s *Service) picoArg() string {
	if s.dialect() == port.DialectPostgres {
		return "?::numeric"
	}
	return "?"
}

func picoSplitOf(p fixedpoint.Uint128Pico) (string, int64, int64, error) {
	if err := p.ValidateRowMicrosBacked(); err != nil {
		return "", 0, 0, err
	}
	text, err := p.FormatZeroPadded38()
	if err != nil {
		return "", 0, 0, err
	}
	micros, rem, overflowed := fixedpoint.SplitBigIntMicrosAndRem(p)
	if overflowed {
		return "", 0, 0, fmt.Errorf("%w: pico value exceeds micros backing", ErrInvalidInput)
	}
	return text, micros, rem, nil
}

func parsePicoText(txt string) (fixedpoint.Uint128Pico, error) {
	txt = strings.TrimSpace(txt)
	if len(txt) == 38 {
		return fixedpoint.ParseZeroPadded38(txt)
	}
	return fixedpoint.ParseDecimalStr(txt)
}

func validateScope(scope Scope) error {
	if !staging.ValidScopeID(scope.OrgID) || !staging.ValidScopeID(scope.ProjectID) || !staging.ValidScopeID(scope.EnvID) {
		return fmt.Errorf("%w: invalid tenant scope", ErrInvalidInput)
	}
	if scope.VirtualKeyID != "" && !staging.ValidScopeID(scope.VirtualKeyID) {
		return fmt.Errorf("%w: invalid virtual key id", ErrInvalidInput)
	}
	return nil
}

// hmacHex is the stored single-use nonce verifier (64 hex chars).
func (s *Service) hmacHex(sessionID, token string) string {
	mac := hmac.New(sha256.New, s.HMACKey)
	mac.Write([]byte("tanpopo:realtime:v1\x00"))
	mac.Write([]byte(sessionID))
	mac.Write([]byte{0})
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

const sessionColumns = `id, org_id, project_id, virtual_key_id, mode, connection_id,
	escrow_id, connect_token_expires_at_ms, max_session_end_ms,
	audio_input_millis, audio_output_millis, settled_picos,
	settlement_accuracy, state, created_at_ms, closed_at_ms`

type sessionRow struct {
	rec      SessionRecord
	nonceMAC string
	hasNonce bool
}

func (s *Service) loadTx(ctx context.Context, tx *sql.Tx, orgID, sessionID string) (*sessionRow, error) {
	// resume_ticket_hmac shares the nonce column: it holds the
	// single-use handshake HMAC before redemption and the resume
	// ticket HMAC after a drain handoff.
	q := s.q(`SELECT ` + sessionColumns + `, resume_ticket_hmac
		FROM realtime_sessions WHERE org_id = ? AND id = ?`)
	row := tx.QueryRowContext(ctx, q, orgID, sessionID)
	// Scan manually: sessionColumns ends at closed_at_ms, then MAC.
	r, err := scanSessionWithMAC(row)
	return r, err
}

func scanSessionWithMAC(row *sql.Row) (*sessionRow, error) {
	var r sessionRow
	var vk sql.NullString
	var settledText string
	var closed sql.NullInt64
	var mac sql.NullString
	err := row.Scan(
		&r.rec.ID, &r.rec.OrgID, &r.rec.ProjectID, &vk, &r.rec.Mode,
		&r.rec.ConnectionID, &r.rec.EscrowID, &r.rec.ConnectTokenExpiresAtMs,
		&r.rec.MaxSessionEndMs, &r.rec.AudioInputMillis, &r.rec.AudioOutputMillis,
		&settledText, &r.rec.SettlementAccuracy, &r.rec.State, &r.rec.CreatedAtMs, &closed, &mac)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if vk.Valid {
		r.rec.VirtualKeyID = vk.String
	}
	if closed.Valid {
		r.rec.ClosedAtMs = closed.Int64
		r.rec.HasClosedAt = true
	}
	if mac.Valid && mac.String != "" {
		r.nonceMAC = mac.String
		r.hasNonce = true
	}
	p, perr := parsePicoText(settledText)
	if perr != nil {
		return nil, perr
	}
	r.rec.SettledPicos = p
	return &r, nil
}

// Get loads one session within the tenant org (cross-tenant probes
// return ErrNotFound, non-disclosing).
func (s *Service) Get(ctx context.Context, scope Scope, sessionID string) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, ErrInvalidInput
	}
	var out *SessionRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		rec := row.rec
		out = &rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Create admits (capability gate), prices, escrows, and persists one
// CONNECT_TOKEN_ISSUED session. Direct admission is evaluated before
// any pricing or escrow mutation, so a 422 denial spends nothing.
func (s *Service) Create(ctx context.Context, scope Scope, req CreateRequest) (*CreatedSession, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = ModeGoverned
	}
	if mode != ModeDirect && mode != ModeGoverned {
		return nil, fmt.Errorf("%w: unsupported mode %q", ErrInvalidInput, req.Mode)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" || len(model) > 128 {
		return nil, fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if strings.TrimSpace(req.Instructions) != "" || len(req.Tools) > 0 {
		// SA PR #95 Low: session-scoped instructions/tools cannot be
		// bound through the broker/dialer ports yet (no DDL column);
		// reject explicitly instead of silently dropping them so
		// direct-mode lock claims never silently evaporate.
		return nil, fmt.Errorf("%w: session-scoped instructions/tools binding is not yet available", ErrInvalidInput)
	}
	ttlMs := req.ConnectTokenTTLMs
	if ttlMs == 0 {
		ttlMs = DefaultConnectTokenTTLMs
	}
	if ttlMs < MinConnectTokenTTLMs || ttlMs > MaxConnectTokenTTLMs {
		return nil, fmt.Errorf("%w: connect_token_ttl_ms must be within 10000..60000", ErrInvalidInput)
	}
	durMs := req.MaxSessionDurationMs
	if durMs <= 0 || durMs > MaxSessionDurationCapMs {
		return nil, fmt.Errorf("%w: max_session_duration_ms out of bounds", ErrInvalidInput)
	}
	if durMs < ttlMs {
		return nil, fmt.Errorf("%w: max_session_duration_ms must cover the connect-token TTL", ErrInvalidInput)
	}
	connID, initialPicos, tranchePicos, err := s.Pricer.EstimateSession(ctx, scope, model, mode, durMs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, err)
	}
	if !staging.ValidScopeID(connID) {
		return nil, ErrConnectionUnresolved
	}
	if initialPicos.IsZero() || tranchePicos.IsZero() {
		return nil, fmt.Errorf("%w: session pricing must be positive", ErrRateCardUnresolved)
	}
	caps, err := s.Caps.Capabilities(ctx, scope, connID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCapabilitiesUnresolved, err)
	}
	policy, err := s.Policy.Policy(ctx, scope, connID, model)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPolicyUnresolved, err)
	}
	if req.AcceptCeilingSettlement {
		policy.AcceptCeilingSettlement = true
	}
	if mode == ModeDirect {
		if unsat := EvaluateDirectAdmission(policy, caps); len(unsat) > 0 {
			return nil, &CapabilityMismatchError{Unsatisfied: unsat}
		}
	} else {
		if unsat := EvaluateGovernedAdmission(policy, caps, false); len(unsat) > 0 {
			for _, u := range unsat {
				if u.Control == "raw_audio_dlp_without_stt_gate" {
					return nil, ErrRawAudioDLPUnsupported
				}
			}
			return nil, fmt.Errorf("%w: governed proxy unsupported by provider adapter", ErrInvalidInput)
		}
	}
	now := s.now()
	tokenExpires := now + ttlMs
	maxEnd := now + durMs
	sessionID, err := s.MintID(idgen.PrefixRealtimeSession)
	if err != nil {
		return nil, err
	}
	escrowID, err := s.MintID(idgen.PrefixEscrow)
	if err != nil {
		return nil, err
	}
	// Governed handshake nonce is minted BEFORE the escrow exists:
	// a mint failure then strands nothing (CR PR #95). Only its HMAC
	// is persisted. Direct sessions persist no nonce (the provider
	// token is single-tracked upstream; redemption is reported
	// back through RedeemDirect with proof).
	var nonceMAC any
	connectToken := ""
	if mode == ModeGoverned {
		connectToken, err = s.MintToken()
		if err != nil {
			return nil, err
		}
		nonceMAC = s.hmacHex(sessionID, connectToken)
	}
	if _, _, _, serr := picoSplitOf(fixedpoint.Uint128Pico{}); serr != nil {
		return nil, serr
	}
	ledgerIDs, err := s.Ledger.ResolveActiveLedgers(ctx, scope.OrgID, scope.ProjectID, scope.EnvID, scope.VirtualKeyID)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			return nil, ErrLedgerUnresolved
		}
		return nil, err
	}
	var escrow *ledger.BudgetEscrow
	var lastBudgetErr error
	for _, ledgerID := range ledgerIDs {
		esc, cerr := s.Ledger.CreateBudgetEscrow(ctx, ledger.CreateEscrowRequest{
			ID: escrowID, OrgID: scope.OrgID,
			ProjectID: scope.ProjectID, EnvID: scope.EnvID, VirtualKeyID: scope.VirtualKeyID,
			LedgerID: ledgerID, EscrowKind: "SESSION_ESCROW", OwnerResourceID: sessionID,
			BillingPeriodRefMs: now, EscrowedPicos: initialPicos,
			ExpiresAtMs: maxEnd,
		})
		if cerr == nil {
			escrow = esc
			break
		}
		var budgetErr *ledger.BudgetExceededError
		if errors.As(cerr, &budgetErr) {
			lastBudgetErr = cerr
			continue
		}
		return nil, cerr
	}
	if escrow == nil {
		if lastBudgetErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrEscrowBudgetExceeded, lastBudgetErr)
		}
		return nil, ErrLedgerUnresolved
	}
	rec := &SessionRecord{
		ID: sessionID, OrgID: scope.OrgID, ProjectID: scope.ProjectID,
		VirtualKeyID: scope.VirtualKeyID, Mode: mode, ConnectionID: connID,
		EscrowID: escrowID, ConnectTokenExpiresAtMs: tokenExpires,
		MaxSessionEndMs: maxEnd, SettlementAccuracy: AccuracyProjected,
		State: StateConnectTokenIssued, CreatedAtMs: now, Model: model,
	}
	settledText, _, _, serr := picoSplitOf(fixedpoint.Uint128Pico{})
	if serr != nil {
		// Unreachable in practice (zero splits cleanly); kept as a
		// fail-closed guard — the escrow is released untouched.
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
			return nil, errors.Join(serr, fmt.Errorf("escrow compensation release: %w", rerr))
		}
		return nil, serr
	}
	var vkArg any
	if scope.VirtualKeyID != "" {
		vkArg = scope.VirtualKeyID
	}
	// Direct minting happens before the session row persists: a
	// broker failure releases the untouched escrow and leaves no
	// stranded CONNECT_TOKEN_ISSUED row behind.
	var clientSecret string
	var clientSecretExp int64
	if mode == ModeDirect {
		if s.Broker == nil {
			if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
				return nil, errors.Join(ErrDirectBrokerUnwired, fmt.Errorf("escrow compensation release: %w", rerr))
			}
			return nil, ErrDirectBrokerUnwired
		}
		secret, expSec, merr := s.Broker.MintDirectToken(ctx, scope, rec)
		if merr != nil {
			if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
				return nil, errors.Join(merr, fmt.Errorf("escrow compensation release: %w", rerr))
			}
			return nil, merr
		}
		clientSecret = secret
		clientSecretExp = expSec
	}
	insertErr := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`INSERT INTO realtime_sessions (
			id, org_id, project_id, virtual_key_id, mode, connection_id,
			escrow_id, connect_token_expires_at_ms, max_session_end_ms,
			resume_ticket_hmac, audio_input_millis, audio_output_millis,
			settled_picos, settlement_accuracy, state, created_at_ms, closed_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ` + s.picoArg() + `, ?, ?, ?, ?)`)
		_, ierr := tx.ExecContext(ctx, q,
			rec.ID, rec.OrgID, rec.ProjectID, vkArg, rec.Mode, rec.ConnectionID,
			rec.EscrowID, rec.ConnectTokenExpiresAtMs, rec.MaxSessionEndMs,
			nonceMAC, int64(0), int64(0),
			settledText, rec.SettlementAccuracy, rec.State, now, nil)
		return ierr
	})
	if insertErr != nil {
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
			return nil, errors.Join(insertErr, fmt.Errorf("escrow compensation release: %w", rerr))
		}
		return nil, insertErr
	}
	return &CreatedSession{Session: rec, ConnectToken: connectToken, ClientSecret: clientSecret, ClientSecretExpiresAtSec: clientSecretExp, TokenExpiresAtMs: tokenExpires}, nil
}

// Redeem consumes the governed single-use connect token:
// CONNECT_TOKEN_ISSUED -> ACTIVE_STREAMING_OR_RENDERING. The stored
// HMAC nonce is cleared in the same CAS so a token can never redeem
// twice, and the session registers in the ActiveStreamRegistry.
// Handshake expiry is checked only here (bounding the handshake);
// it never affects an already-active session.
func (s *Service) Redeem(ctx context.Context, scope Scope, sessionID, connectToken string) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(connectToken) == "" {
		return nil, ErrInvalidInput
	}
	now := s.now()
	var out *SessionRecord
	var entry *ActiveEntry
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State != StateConnectTokenIssued {
			return ErrInvalidTransition
		}
		if now > row.rec.ConnectTokenExpiresAtMs {
			return ErrConnectTokenExpired
		}
		if !row.hasNonce || !hmac.Equal([]byte(row.nonceMAC), []byte(s.hmacHex(sessionID, connectToken))) {
			return ErrConnectTokenMismatch
		}
		q := s.q(`UPDATE realtime_sessions
			SET state = ?, resume_ticket_hmac = NULL
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, StateActiveStreaming, scope.OrgID, sessionID, StateConnectTokenIssued)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrInvalidTransition
		}
		rec := row.rec
		rec.State = StateActiveStreaming
		out = &rec
		entry = &ActiveEntry{
			SessionID: rec.ID, OrgID: rec.OrgID, ProjectID: rec.ProjectID,
			PrincipalID: scope.PrincipalID, VirtualKeyID: rec.VirtualKeyID,
			ConnectionID: rec.ConnectionID, Mode: rec.Mode, EscrowID: rec.EscrowID,
			LastTrancheMs: now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.Mode == ModeGoverned {
		s.Registry.Register(entry)
	}
	return out, nil
}

// DirectRedemptionProof is provider evidence that the client
// redeemed its ephemeral token (PR #95 review). Without it, direct
// redemption would let any authenticated org principal flip state
// with no upstream evidence; the governed path's HMAC nonce is the
// analogue, and there is no nonce column usage for direct sessions.
type DirectRedemptionProof struct {
	ProviderReportVerified bool
}

var ErrRedemptionProofRequired = errors.New("realtime: verified provider redemption report required")

// RedeemDirect marks a DIRECT_EPHEMERAL_BROKER session active when
// the provider reports the client redeemed its ephemeral token.
// Proof is mandatory (see DirectRedemptionProof).
func (s *Service) RedeemDirect(ctx context.Context, scope Scope, sessionID string, proof DirectRedemptionProof) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, ErrInvalidInput
	}
	if !proof.ProviderReportVerified {
		return nil, ErrRedemptionProofRequired
	}
	now := s.now()
	var out *SessionRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		if row.rec.Mode != ModeDirect {
			return ErrInvalidTransition
		}
		if row.rec.State != StateConnectTokenIssued {
			return ErrInvalidTransition
		}
		if now > row.rec.ConnectTokenExpiresAtMs {
			return ErrConnectTokenExpired
		}
		q := s.q(`UPDATE realtime_sessions SET state = ?
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, StateActiveStreaming, scope.OrgID, sessionID, StateConnectTokenIssued)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrInvalidTransition
		}
		rec := row.rec
		rec.State = StateActiveStreaming
		out = &rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// NonRedemptionProof is the verified evidence that a connect token
// was never redeemed (LC-08 guard: redeemed == false, provider
// uses==1/non-redemption verified upstream).
type NonRedemptionProof struct {
	Verified bool
}

// ExpireConnectToken reaps an elapsed handshake. From
// ACTIVE_STREAMING_OR_RENDERING it always fails with the canonical
// 409 active_session_not_unredeemed — token expiry never retroactively
// unredeems an established session. From CONNECT_TOKEN_ISSUED it
// requires verified non-redemption proof; without proof the escrow is
// retained untouched (AC-127-04 conservative law). With proof the
// session transitions to CONNECT_TOKEN_EXPIRED_UNREDEEMED and the
// untouched escrow releases with zero-egress proof.
func (s *Service) ExpireConnectToken(ctx context.Context, scope Scope, sessionID string, proof NonRedemptionProof) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, ErrInvalidInput
	}
	now := s.now()
	var out *SessionRecord
	escrowID := ""
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		switch row.rec.State {
		case StateActiveStreaming, StateClosingSettling:
			return ErrActiveSessionNotUnredeemed
		case StateConnectTokenExpiredUnred:
			// Retry/resume path (PR #95 review): a prior attempt
			// transitioned the session but failed the escrow
			// release. Driving the idempotent release below to
			// completion (instead of ErrInvalidTransition) keeps
			// the escrow from stranding forever.
			if !proof.Verified {
				return ErrNonRedemptionProofRequired
			}
			rec := row.rec
			out = &rec
			escrowID = rec.EscrowID
			return nil
		case StateConnectTokenIssued:
		default:
			return ErrInvalidTransition
		}
		if now <= row.rec.ConnectTokenExpiresAtMs {
			return fmt.Errorf("%w: connect token has not elapsed yet", ErrInvalidTransition)
		}
		if !proof.Verified {
			return ErrNonRedemptionProofRequired
		}
		// Governed sessions carry a live nonce HMAC until redemption;
		// its presence independently proves non-redemption. A cleared
		// nonce on an ISSUED row means a resume ticket is outstanding
		// — still provably unredeemed as a handshake.
		q := s.q(`UPDATE realtime_sessions
			SET state = ?, resume_ticket_hmac = NULL, closed_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, StateConnectTokenExpiredUnred, now, scope.OrgID, sessionID, StateConnectTokenIssued)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrInvalidTransition
		}
		rec := row.rec
		rec.State = StateConnectTokenExpiredUnred
		rec.ClosedAtMs = now
		rec.HasClosedAt = true
		out = &rec
		escrowID = rec.EscrowID
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Never redeemed => verifiably zero egress: release the escrow.
	// Idempotent in the ledger (already-released rows replay), so a
	// retry after a partial failure converges; on an already
	// terminal session only an still-ACTIVE escrow needs release.
	esc, gerr := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, escrowID)
	if gerr != nil {
		return nil, gerr
	}
	if esc.State == ledger.EscrowStateActive {
		if _, rerr := s.Ledger.ReleaseBudgetEscrow(ctx, scope.OrgID, escrowID, true); rerr != nil {
			return nil, errors.Join(rerr, fmt.Errorf("realtime: post-transition escrow release failed for %s", sessionID))
		}
	}
	s.Registry.Unregister(sessionID)
	return out, nil
}

// AddAudioMillis accumulates metered audio millis on an ACTIVE
// session (governed pump metering, AC-127-02).
func (s *Service) AddAudioMillis(ctx context.Context, scope Scope, sessionID string, inputMs, outputMs int64) error {
	if err := validateScope(scope); err != nil {
		return err
	}
	if strings.TrimSpace(sessionID) == "" || inputMs < 0 || outputMs < 0 {
		return ErrInvalidInput
	}
	if inputMs == 0 && outputMs == 0 {
		return nil
	}
	return s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`UPDATE realtime_sessions
			SET audio_input_millis = audio_input_millis + ?,
				audio_output_millis = audio_output_millis + ?
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, inputMs, outputMs, scope.OrgID, sessionID, StateActiveStreaming)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			// Distinguish missing session from wrong state without
			// leaking cross-tenant existence.
			if _, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID); lerr != nil {
				return lerr
			}
			return ErrInvalidTransition
		}
		return nil
	})
}

// MaybeExtendTranche renews SESSION_ESCROW by one rolling 30s tranche
// when due for an ACTIVE governed session (AC-127-02). It reports
// whether an extension was booked. Budget exhaustion returns
// ErrEscrowBudgetExceeded so the pump can sever with close 4429.
func (s *Service) MaybeExtendTranche(ctx context.Context, scope Scope, sessionID string, tranchePicos fixedpoint.Uint128Pico) (bool, error) {
	if err := validateScope(scope); err != nil {
		return false, err
	}
	entry, ok := s.Registry.Get(sessionID)
	if !ok || entry.OrgID != scope.OrgID {
		return false, fmt.Errorf("%w: session is not actively registered on this pod", ErrInvalidTransition)
	}
	now := s.now()
	lastTranche, _ := s.Registry.LastTrancheMs(sessionID)
	if now-lastTranche < TrancheRenewalMs {
		return false, nil
	}
	rec, err := s.Get(ctx, scope, sessionID)
	if err != nil {
		return false, err
	}
	if rec.State != StateActiveStreaming {
		return false, fmt.Errorf("%w: session is not active", ErrInvalidTransition)
	}
	newExpiry := rec.MaxSessionEndMs
	if _, err := s.Ledger.ExtendSessionEscrow(ctx, scope.OrgID, rec.EscrowID, tranchePicos, newExpiry); err != nil {
		var budgetErr *ledger.BudgetExceededError
		if errors.As(err, &budgetErr) {
			return false, fmt.Errorf("%w: %v", ErrEscrowBudgetExceeded, err)
		}
		return false, err
	}
	s.Registry.SetLastTrancheMs(sessionID, now)
	return true, nil
}

// SettlementInput carries terminal metering for Close/Terminate.
type SettlementInput struct {
	AudioInputMs  int64
	AudioOutputMs int64
	// UsageKnown: authoritative incurred usage is available (governed
	// pump counters or provider usage report). When false on a
	// redeemed session, Close books the full escrow as UNRECONCILED.
	UsageKnown bool
	// IncurredPicos overrides pricer-derived cost when the caller
	// (worker/finalizer) already priced the session.
	IncurredPicos fixedpoint.Uint128Pico
	HasIncurred   bool
	Model         string // reload fallback when the row (no DDL column) lacks it
}

// settleTerminal books the escrow settlement and CASes the session to
// its terminal state. Caller must hold no tx. Accuracy derives from
// usage knowledge: known+priced => ACTUAL (ESTIMATED on fallback
// pricing), unknown redeemed => full-escrow UNRECONCILED, never zero.
func (s *Service) settleTerminal(ctx context.Context, scope Scope, row *sessionRow, toState string, in SettlementInput) (*SessionRecord, error) {
	now := s.now()
	accuracy := AccuracyActual
	incurred := in.IncurredPicos
	if !in.HasIncurred {
		// Price from final accumulated millis.
		inMs := row.rec.AudioInputMillis + in.AudioInputMs
		outMs := row.rec.AudioOutputMillis + in.AudioOutputMs
		if in.UsageKnown {
			model := row.rec.Model
			if model == "" {
				model = in.Model
			}
			cost, fallback, perr := s.Pricer.SessionCost(ctx, scope, model, inMs, outMs)
			if perr != nil {
				return nil, fmt.Errorf("%w: %v", ErrRateCardUnresolved, perr)
			}
			incurred = cost
			if fallback {
				accuracy = AccuracyEstimated
			}
		}
	}
	if !in.UsageKnown {
		// Redeemed session with unknown usage: retain conservative
		// full-escrow exposure (AC-127-04, BRULE-018).
		esc, gerr := s.Ledger.GetBudgetEscrow(ctx, scope.OrgID, row.rec.EscrowID)
		if gerr != nil {
			return nil, gerr
		}
		incurred = esc.EscrowedPicos
		accuracy = AccuracyUnreconciled
	}
	esc, err := s.Ledger.SettleSessionEscrow(ctx, scope.OrgID, row.rec.EscrowID, incurred, accuracy)
	if err != nil {
		return nil, err
	}
	// The session row records the escrow's actual terminal accuracy:
	// on an idempotent-replay race the winner's state governs, not
	// this caller's requested accuracy (PR #95 review).
	switch esc.State {
	case ledger.EscrowStateSettledActual:
		accuracy = AccuracyActual
	case ledger.EscrowStateSettledEstimated:
		accuracy = AccuracyEstimated
	case ledger.EscrowStateSettledUnreconciled:
		accuracy = AccuracyUnreconciled
	}
	settledText, _, _, serr := picoSplitOf(esc.SettledPicos)
	if serr != nil {
		return nil, serr
	}
	var out *SessionRecord
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		q := s.q(`UPDATE realtime_sessions
			SET audio_input_millis = audio_input_millis + ?,
				audio_output_millis = audio_output_millis + ?,
				settled_picos = ` + s.picoArg() + `,
				settlement_accuracy = ?, state = ?, closed_at_ms = ?, resume_ticket_hmac = NULL
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q,
			in.AudioInputMs, in.AudioOutputMs, settledText,
			accuracy, toState, now, scope.OrgID, row.rec.ID, row.rec.State)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			// A racing finalizer already terminated the session:
			// observe its terminal row (escrow settlement above is
			// idempotent-replay safe).
			fresh, lerr := s.loadTx(ctx, tx, scope.OrgID, row.rec.ID)
			if lerr != nil {
				return lerr
			}
			rec := fresh.rec
			out = &rec
			return nil
		}
		rec := row.rec
		rec.AudioInputMillis += in.AudioInputMs
		rec.AudioOutputMillis += in.AudioOutputMs
		rec.SettledPicos = esc.SettledPicos
		rec.SettlementAccuracy = accuracy
		rec.State = toState
		rec.ClosedAtMs = now
		rec.HasClosedAt = true
		out = &rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Registry.Unregister(row.rec.ID)
	return out, nil
}

// Close settles an ACTIVE session client-closed (LC-08:
// ACTIVE -> CLOSING_SETTLING -> COMPLETED, booked atomically here).
// Idempotent: closing a COMPLETED session returns it verbatim.
func (s *Service) Close(ctx context.Context, scope Scope, sessionID string, in SettlementInput) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" || in.AudioInputMs < 0 || in.AudioOutputMs < 0 {
		return nil, ErrInvalidInput
	}
	var row *sessionRow
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		lrow, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		row = lrow
		return lerr
	})
	if err != nil {
		return nil, err
	}
	switch row.rec.State {
	case StateCompleted:
		rec := row.rec
		return &rec, nil
	case StateActiveStreaming, StateClosingSettling:
	default:
		return nil, ErrInvalidTransition
	}
	return s.settleTerminal(ctx, scope, row, StateCompleted, in)
}

// TerminatePolicy settles an ACTIVE session terminated by policy
// (revocation, DLP violation, budget exhaustion; LC-08 ->
// TERMINATED_POLICY). Incurred usage to the termination point
// settles exactly once.
func (s *Service) TerminatePolicy(ctx context.Context, scope Scope, sessionID string, in SettlementInput) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" || in.AudioInputMs < 0 || in.AudioOutputMs < 0 {
		return nil, ErrInvalidInput
	}
	var row *sessionRow
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		lrow, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		row = lrow
		return lerr
	})
	if err != nil {
		return nil, err
	}
	switch row.rec.State {
	case StateTerminatedPolicy:
		rec := row.rec
		return &rec, nil
	case StateActiveStreaming, StateClosingSettling:
	default:
		return nil, ErrInvalidTransition
	}
	return s.settleTerminal(ctx, scope, row, StateTerminatedPolicy, in)
}

// DrainFrame is the tanpopo.session.draining control frame payload
// emitted to the client at a rolling-drain handoff (ADR-CAND-23 §4.3).
type DrainFrame struct {
	Type         string `json:"type"`
	SessionID    string `json:"session_id"`
	ResumeTicket string `json:"resume_ticket"`
	DeadlineMs   int64  `json:"deadline_ms"`
}

// BeginDrain checkpoints an ACTIVE session for pod handoff: mints a
// single-use resume ticket (only its HMAC persists) and returns the
// draining control frame. The session row stays ACTIVE — the ticket
// is the fencing mechanism, claimed exactly once by Resume.
func (s *Service) BeginDrain(ctx context.Context, scope Scope, sessionID string, deadlineMs int64) (*DrainFrame, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, ErrInvalidInput
	}
	now := s.now()
	if deadlineMs <= 0 {
		deadlineMs = now + 90_000
	}
	ticket, err := s.MintToken()
	if err != nil {
		return nil, err
	}
	// Ticket wire form carries the rst_ prefix like other handles.
	wire := ticket
	if !strings.HasPrefix(wire, "rst_") {
		wire = "rst_" + wire
	}
	ticketMAC := s.hmacHex(sessionID, ticket)
	err = s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State != StateActiveStreaming {
			return ErrInvalidTransition
		}
		q := s.q(`UPDATE realtime_sessions SET resume_ticket_hmac = ?
			WHERE org_id = ? AND id = ? AND state = ?`)
		res, uerr := tx.ExecContext(ctx, q, ticketMAC, scope.OrgID, sessionID, StateActiveStreaming)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrInvalidTransition
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &DrainFrame{
		Type:         "tanpopo.session.draining",
		SessionID:    sessionID,
		ResumeTicket: wire,
		DeadlineMs:   deadlineMs,
	}, nil
}

// Resume claims a single-use drain resume ticket on an ACTIVE
// session: the HMAC is cleared in the claiming CAS (replay fails),
// and the session re-registers on this pod. The same SESSION_ESCROW
// stays attached — 0 dropped turns, 0 double-charge (ADR §4.3).
func (s *Service) Resume(ctx context.Context, scope Scope, sessionID, ticket string) (*SessionRecord, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ticket) == "" {
		return nil, ErrInvalidInput
	}
	raw := strings.TrimPrefix(strings.TrimSpace(ticket), "rst_")
	now := s.now()
	var out *SessionRecord
	err := s.withOrgTx(ctx, scope.OrgID, func(tx *sql.Tx) error {
		row, lerr := s.loadTx(ctx, tx, scope.OrgID, sessionID)
		if lerr != nil {
			return lerr
		}
		if row.rec.State != StateActiveStreaming {
			return ErrInvalidTransition
		}
		if !row.hasNonce || !hmac.Equal([]byte(row.nonceMAC), []byte(s.hmacHex(sessionID, raw))) {
			return ErrConnectTokenMismatch
		}
		q := s.q(`UPDATE realtime_sessions SET resume_ticket_hmac = NULL
			WHERE org_id = ? AND id = ? AND state = ? AND resume_ticket_hmac = ?`)
		res, uerr := tx.ExecContext(ctx, q, scope.OrgID, sessionID, StateActiveStreaming, row.nonceMAC)
		if uerr != nil {
			return uerr
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrConnectTokenMismatch
		}
		rec := row.rec
		out = &rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Registry.Register(&ActiveEntry{
		SessionID: out.ID, OrgID: out.OrgID, ProjectID: out.ProjectID,
		PrincipalID: scope.PrincipalID, VirtualKeyID: out.VirtualKeyID,
		ConnectionID: out.ConnectionID, Mode: out.Mode, EscrowID: out.EscrowID,
		LastTrancheMs: now,
	})
	return out, nil
}
