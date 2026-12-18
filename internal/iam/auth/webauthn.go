// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Local WebAuthn passkeys (FEAT-060 / BR-060-02): registration (fmt "none"
// and packed self-attestation) and assertion verification with stateless
// HMAC-bound challenges (nonce || expiry || truncated MAC, <= 5m), RP/origin
// binding, UV requirement, and monotonic signature counters. COSE keys are
// stored verbatim (CBOR) in mfa_enrollments.sealed_secret_or_cose_key.

const (
	webauthnChallengeTTLMs  = 5 * 60 * 1000
	webauthnChallengeMacLen = 16
)

var (
	ErrWebAuthnChallengeInvalid = errors.New("auth: webauthn_challenge_invalid")
	ErrWebAuthnVerification     = errors.New("auth: webauthn_verification_failed")
	ErrWebAuthnUnsupported      = errors.New("auth: webauthn_unsupported")
)

// --- Minimal CBOR decoder (definite-length majors 0-5, tag unwrap) ---

type cborReader struct {
	data []byte
	pos  int
}

func (r *cborReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, errors.New("cbor: unexpected EOF")
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *cborReader) readN(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.data) {
		return nil, errors.New("cbor: length out of bounds")
	}
	b := r.data[r.pos : r.pos+n]
	r.pos += n
	return b, nil
}

func (r *cborReader) readArg(info byte) (uint64, error) {
	switch {
	case info < 24:
		return uint64(info), nil
	case info == 24:
		b, err := r.readByte()
		return uint64(b), err
	case info == 25:
		b, err := r.readN(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(b)), nil
	case info == 26:
		b, err := r.readN(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(b)), nil
	case info == 27:
		b, err := r.readN(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(b), nil
	default:
		return 0, errors.New("cbor: indefinite or reserved additional info")
	}
}

const (
	cborMaxDepth  = 32
	cborMaxBytes  = 256 * 1024
	cborMaxItems  = 4096
)

func (r *cborReader) decode() (any, error) { return r.decodeAt(0) }

func (r *cborReader) decodeAt(depth int) (any, error) {
	if depth > cborMaxDepth {
		return nil, errors.New("cbor: nesting too deep")
	}
	ib, err := r.readByte()
	if err != nil {
		return nil, err
	}
	major, info := ib>>5, ib&0x1f
	switch major {
	case 0:
		v, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		return v, nil
	case 1:
		v, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		return -1 - int64(v), nil
	case 2:
		n, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		if n > uint64(len(r.data)) {
			return nil, errors.New("cbor: byte string too large")
		}
		return r.readN(int(n))
	case 3:
		n, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		if n > uint64(len(r.data)) {
			return nil, errors.New("cbor: text string too large")
		}
		b, err := r.readN(int(n))
		if err != nil {
			return nil, err
		}
		return string(b), nil
	case 4:
		n, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, errors.New("cbor: array too large")
		}
		out := make([]any, 0, n)
		for i := uint64(0); i < n; i++ {
			v, err := r.decodeAt(depth + 1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 5:
		n, err := r.readArg(info)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, errors.New("cbor: map too large")
		}
		out := make(map[any]any, n)
		for i := uint64(0); i < n; i++ {
			k, err := r.decodeAt(depth + 1)
			if err != nil {
				return nil, err
			}
			v, err := r.decodeAt(depth + 1)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case 6:
		if _, err := r.readArg(info); err != nil {
			return nil, err
		}
		return r.decodeAt(depth + 1)
	default:
		return nil, errors.New("cbor: unsupported major type")
	}
}

func decodeCBOR(data []byte) (any, int, error) {
	if len(data) > cborMaxBytes {
		return nil, 0, errors.New("cbor: payload too large")
	}
	r := &cborReader{data: data}
	v, err := r.decode()
	return v, r.pos, err
}

// --- Challenge binding ---

func (s *LocalService) newWebAuthnChallenge(principalID, sessionID, rpID string, nowMs int64) ([]byte, error) {
	if !s.mfaConfigured() {
		return nil, ErrMFANotConfigured
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	var exp [8]byte
	binary.BigEndian.PutUint64(exp[:], uint64(nowMs+webauthnChallengeTTLMs))
	mac := hmac.New(sha256.New, s.derivedKey("tanpopo-webauthn-challenge-v1\x00"))
	mac.Write(nonce)
	mac.Write(exp[:])
	mac.Write([]byte(principalID + "|" + sessionID + "|" + rpID))
	full := mac.Sum(nil)
	challenge := make([]byte, 0, 32+8+webauthnChallengeMacLen)
	challenge = append(challenge, nonce...)
	challenge = append(challenge, exp[:]...)
	challenge = append(challenge, full[:webauthnChallengeMacLen]...)
	return challenge, nil
}

func (s *LocalService) verifyWebAuthnChallenge(challenge []byte, principalID, sessionID, rpID string, nowMs int64) error {
	if len(challenge) != 32+8+webauthnChallengeMacLen {
		return ErrWebAuthnChallengeInvalid
	}
	nonce := challenge[:32]
	exp := int64(binary.BigEndian.Uint64(challenge[32:40]))
	gotMAC := challenge[40:]
	if nowMs > exp {
		return ErrWebAuthnChallengeInvalid
	}
	mac := hmac.New(sha256.New, s.derivedKey("tanpopo-webauthn-challenge-v1\x00"))
	mac.Write(nonce)
	mac.Write(challenge[32:40])
	mac.Write([]byte(principalID + "|" + sessionID + "|" + rpID))
	want := mac.Sum(nil)[:webauthnChallengeMacLen]
	if subtle.ConstantTimeCompare(want, gotMAC) != 1 {
		return ErrWebAuthnChallengeInvalid
	}
	// Single-use fence: a challenge nonce verifies exactly once.
	var nonceKey [32]byte
	copy(nonceKey[:], nonce)
	s.challengeMu.Lock()
	defer s.challengeMu.Unlock()
	if s.usedChallenges == nil {
		s.usedChallenges = map[[32]byte]int64{}
	}
	if len(s.usedChallenges) > 4096 {
		for n, e := range s.usedChallenges {
			if nowMs > e {
				delete(s.usedChallenges, n)
			}
		}
	}
	if _, seen := s.usedChallenges[nonceKey]; seen {
		return ErrWebAuthnChallengeInvalid
	}
	s.usedChallenges[nonceKey] = exp
	return nil
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func decodeB64url(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
}

// --- Ceremony option payloads (JSON wire shapes) ---

type WebAuthnPublicKeyCredParams struct {
	Type string `json:"type"`
	Alg  int    `json:"alg"`
}

type WebAuthnRegisterOptions struct {
	Challenge              string                         `json:"challenge"`
	RP                     WebAuthnRP                     `json:"rp"`
	User                   WebAuthnUser                   `json:"user"`
	PubKeyCredParams       []WebAuthnPublicKeyCredParams  `json:"pubKeyCredParams"`
	AuthenticatorSelection map[string]any                 `json:"authenticatorSelection"`
	ExcludeCredentials     []WebAuthnCredentialDescriptor `json:"excludeCredentials"`
	Attestation            string                         `json:"attestation"`
}

type WebAuthnAssertOptions struct {
	Challenge        string                         `json:"challenge"`
	RPID             string                         `json:"rpId"`
	AllowCredentials []WebAuthnCredentialDescriptor `json:"allowCredentials"`
	UserVerification string                         `json:"userVerification"`
}

type WebAuthnRP struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type WebAuthnUser struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type WebAuthnCredentialDescriptor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// WebAuthnAttestation is the client attestationObject payload (b64url).
type WebAuthnAttestation struct {
	AttestationObject string `json:"attestation_object"`
	ClientDataJSON    string `json:"client_data_json"`
}

// WebAuthnAssertion is the client assertion payload (all b64url fields).
type WebAuthnAssertion struct {
	CredentialID      string `json:"credential_id"`
	AuthenticatorData string `json:"authenticator_data"`
	ClientDataJSON    string `json:"client_data_json"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
}

// WebAuthnRegisterOptionsFor builds registration options for one session.
func (s *LocalService) WebAuthnRegisterOptionsFor(ctx context.Context, principalID string, orgID *string, sessionID, rpID, label string) (*WebAuthnRegisterOptions, error) {
	challenge, err := s.newWebAuthnChallenge(principalID, sessionID, rpID, s.nowMs())
	if err != nil {
		return nil, err
	}
	flags, _ := s.loadPrincipalFlags(ctx, principalID, orgID)
	userID := principalID
	userName := principalID
	if flags != nil && flags.Email != "" {
		userName = flags.Email
	}
	// Exclude already-registered credentials for this principal.
	var exclude []WebAuthnCredentialDescriptor
	rows, err := s.listWebAuthnCredentialIDs(ctx, principalID, orgID)
	if err == nil {
		for _, cid := range rows {
			exclude = append(exclude, WebAuthnCredentialDescriptor{Type: "public-key", ID: cid})
		}
	}
	if exclude == nil {
		exclude = []WebAuthnCredentialDescriptor{}
	}
	return &WebAuthnRegisterOptions{
		Challenge: b64url(challenge),
		RP:        WebAuthnRP{ID: rpID, Name: "Tanpopo"},
		User:      WebAuthnUser{ID: b64url([]byte(userID)), Name: userName, DisplayName: userName},
		PubKeyCredParams: []WebAuthnPublicKeyCredParams{
			{Type: "public-key", Alg: -7},
			{Type: "public-key", Alg: -257},
			{Type: "public-key", Alg: -8},
		},
		AuthenticatorSelection: map[string]any{
			"userVerification":   "required",
			"residentKey":        "preferred",
			"requireResidentKey": false,
		},
		ExcludeCredentials: exclude,
		Attestation:        "direct",
	}, nil
}

// WebAuthnAssertOptionsFor builds assertion options for one session.
func (s *LocalService) WebAuthnAssertOptionsFor(ctx context.Context, principalID string, orgID *string, sessionID, rpID string) (*WebAuthnAssertOptions, error) {
	challenge, err := s.newWebAuthnChallenge(principalID, sessionID, rpID, s.nowMs())
	if err != nil {
		return nil, err
	}
	var allow []WebAuthnCredentialDescriptor
	rows, err := s.listWebAuthnCredentialIDs(ctx, principalID, orgID)
	if err == nil {
		for _, cid := range rows {
			allow = append(allow, WebAuthnCredentialDescriptor{Type: "public-key", ID: cid})
		}
	}
	if allow == nil {
		allow = []WebAuthnCredentialDescriptor{}
	}
	return &WebAuthnAssertOptions{
		Challenge: b64url(challenge), RPID: rpID,
		AllowCredentials: allow, UserVerification: "required",
	}, nil
}

func (s *LocalService) listWebAuthnCredentialIDs(ctx context.Context, principalID string, orgID *string) ([]string, error) {
	q := port.Rebind(s.dialect, `SELECT COALESCE(webauthn_credential_id,'') FROM mfa_enrollments
		WHERE principal_id = ? AND factor_kind = ? AND revoked_at_ms IS NULL AND verified = `+port.BoolExpr(s.dialect, true)+`
		ORDER BY created_at_ms ASC`)
	collect := func(rows *sql.Rows) ([]string, error) {
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var cid string
			if err := rows.Scan(&cid); err != nil {
				return nil, err
			}
			if cid != "" {
				out = append(out, cid)
			}
		}
		return out, rows.Err()
	}
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, q, principalID, FactorWebAuthn)
		if err != nil {
			return nil, err
		}
		return collect(rows)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.setSessionRLSTx(ctx, tx, orgID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, q, principalID, FactorWebAuthn)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin *bool  `json:"crossOrigin,omitempty"`
}

func parseClientData(raw []byte, wantType string) (*clientData, error) {
	var cd clientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return nil, fmt.Errorf("%w: clientDataJSON: %v", ErrWebAuthnVerification, err)
	}
	if cd.Type != wantType {
		return nil, fmt.Errorf("%w: ceremony type %q", ErrWebAuthnVerification, cd.Type)
	}
	if cd.CrossOrigin != nil && *cd.CrossOrigin {
		return nil, fmt.Errorf("%w: cross-origin ceremony rejected", ErrWebAuthnVerification)
	}
	return &cd, nil
}

type authDataParsed struct {
	RPIDHash     []byte
	Flags        byte
	SignCount    uint32
	CredentialID []byte
	COSEKeyRaw   []byte
	COSEKey      map[any]any
	Raw          []byte
}

const (
	flagUP = 0x01
	flagUV = 0x04
	flagAT = 0x40
)

func parseAuthData(raw []byte) (*authDataParsed, error) {
	if len(raw) < 37 {
		return nil, fmt.Errorf("%w: authenticatorData too short", ErrWebAuthnVerification)
	}
	out := &authDataParsed{RPIDHash: raw[:32], Flags: raw[32], Raw: raw}
	out.SignCount = binary.BigEndian.Uint32(raw[33:37])
	if out.Flags&flagAT != 0 {
		if len(raw) < 37+18 {
			return nil, fmt.Errorf("%w: attested credential data truncated", ErrWebAuthnVerification)
		}
		credLen := int(binary.BigEndian.Uint16(raw[53:55]))
		credStart := 55
		credEnd := credStart + credLen
		if credEnd > len(raw) {
			return nil, fmt.Errorf("%w: credential id out of bounds", ErrWebAuthnVerification)
		}
		out.CredentialID = raw[credStart:credEnd]
		keyRaw := raw[credEnd:]
		v, n, err := decodeCBOR(keyRaw)
		if err != nil {
			return nil, fmt.Errorf("%w: COSE key decode: %v", ErrWebAuthnVerification, err)
		}
		m, ok := v.(map[any]any)
		if !ok {
			return nil, fmt.Errorf("%w: COSE key is not a map", ErrWebAuthnVerification)
		}
		out.COSEKey = m
		out.COSEKeyRaw = keyRaw[:n]
	}
	return out, nil
}

func coseInt(m map[any]any, key int64) (int64, bool) {
	v, ok := m[key]
	if !ok && key >= 0 {
		v, ok = m[uint64(key)]
	}
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case uint64:
		if n > uint64(1<<62) {
			return 0, false
		}
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

func coseBytes(m map[any]any, key int64) ([]byte, bool) {
	v, ok := m[key]
	if !ok && key >= 0 {
		v, ok = m[uint64(key)]
	}
	if !ok {
		return nil, false
	}
	b, ok := v.([]byte)
	return b, ok
}

// verifyCOSESignature verifies sig over msg with the COSE public key.
func verifyCOSESignature(cose map[any]any, msg, sig []byte) error {
	kty, ok := coseInt(cose, 1)
	if !ok {
		return fmt.Errorf("%w: COSE kty missing", ErrWebAuthnVerification)
	}
	alg, _ := coseInt(cose, 3)
	switch kty {
	case 2: // EC2
		crv, _ := coseInt(cose, -1)
		if crv != 1 {
			return fmt.Errorf("%w: unsupported EC2 curve %d", ErrWebAuthnUnsupported, crv)
		}
		xBytes, okX := coseBytes(cose, -2)
		yBytes, okY := coseBytes(cose, -3)
		if !okX || !okY {
			return fmt.Errorf("%w: COSE EC2 coordinates missing", ErrWebAuthnVerification)
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return fmt.Errorf("%w: COSE EC2 point off curve", ErrWebAuthnVerification)
		}
		switch alg {
		case -7, 0:
			var parsed struct{ R, S *big.Int }
			if _, err := asn1.Unmarshal(sig, &parsed); err != nil {
				return fmt.Errorf("%w: ECDSA signature parse: %v", ErrWebAuthnVerification, err)
			}
			digest := sha256.Sum256(msg)
			if !ecdsa.Verify(pub, digest[:], parsed.R, parsed.S) {
				return fmt.Errorf("%w: ES256 signature mismatch", ErrWebAuthnVerification)
			}
			return nil
		default:
			return fmt.Errorf("%w: unsupported EC2 alg %d", ErrWebAuthnUnsupported, alg)
		}
	case 3: // RSA
		nBytes, okN := coseBytes(cose, -1)
		eBytes, okE := coseBytes(cose, -2)
		if !okN || !okE {
			return fmt.Errorf("%w: COSE RSA parameters missing", ErrWebAuthnVerification)
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes)}
		for _, b := range eBytes {
			pub.E = pub.E<<8 | int(b)
		}
		if pub.E < 2 {
			return fmt.Errorf("%w: COSE RSA exponent invalid", ErrWebAuthnVerification)
		}
		digest := sha256.Sum256(msg)
		switch alg {
		case -257, -37, 0:
			if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
				return fmt.Errorf("%w: RS256 signature mismatch", ErrWebAuthnVerification)
			}
			return nil
		default:
			return fmt.Errorf("%w: unsupported RSA alg %d", ErrWebAuthnUnsupported, alg)
		}
	case 1: // OKP (Ed25519, crv 6)
		crv, _ := coseInt(cose, -1)
		if crv != 6 {
			return fmt.Errorf("%w: unsupported OKP curve %d", ErrWebAuthnUnsupported, crv)
		}
		xBytes, ok := coseBytes(cose, -2)
		if !ok || len(xBytes) != ed25519.PublicKeySize {
			return fmt.Errorf("%w: COSE Ed25519 key invalid", ErrWebAuthnVerification)
		}
		if !ed25519.Verify(ed25519.PublicKey(xBytes), msg, sig) {
			return fmt.Errorf("%w: EdDSA signature mismatch", ErrWebAuthnVerification)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported COSE kty %d", ErrWebAuthnUnsupported, kty)
	}
}

func (s *LocalService) checkCeremonyBasics(cd *clientData, rpID, expectedOrigin, principalID, sessionID string) error {
	challenge, err := decodeB64url(cd.Challenge)
	if err != nil {
		return fmt.Errorf("%w: challenge encoding", ErrWebAuthnChallengeInvalid)
	}
	if err := s.verifyWebAuthnChallenge(challenge, principalID, sessionID, rpID, s.nowMs()); err != nil {
		return err
	}
	// Fail closed: an empty expected origin (e.g. allowlist miss) never
	// silently disables the ceremony origin check.
	if expectedOrigin == "" || cd.Origin != expectedOrigin {
		return fmt.Errorf("%w: origin mismatch", ErrWebAuthnVerification)
	}
	return nil
}

// RegisterWebAuthn verifies an attestation and stores the passkey.
func (s *LocalService) RegisterWebAuthn(ctx context.Context, principalID string, orgID *string, sessionID, rpID, expectedOrigin, label string, att WebAuthnAttestation) (*MFAEnrollmentView, error) {
	if !s.mfaConfigured() {
		return nil, ErrMFANotConfigured
	}
	attestationObject, err := decodeB64url(att.AttestationObject)
	if err != nil {
		return nil, fmt.Errorf("%w: attestationObject encoding", ErrWebAuthnVerification)
	}
	attMapAny, _, err := decodeCBOR(attestationObject)
	if err != nil {
		return nil, fmt.Errorf("%w: attestationObject CBOR: %v", ErrWebAuthnVerification, err)
	}
	attMap, ok := attMapAny.(map[any]any)
	if !ok {
		return nil, fmt.Errorf("%w: attestationObject is not a map", ErrWebAuthnVerification)
	}
	fmtStr, _ := attMap["fmt"].(string)
	authDataRaw, _ := attMap["authData"].([]byte)
	if len(authDataRaw) == 0 {
		return nil, fmt.Errorf("%w: authData missing", ErrWebAuthnVerification)
	}
	clientDataRaw, err := decodeB64url(att.ClientDataJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: clientDataJSON encoding", ErrWebAuthnVerification)
	}
	cd, err := parseClientData(clientDataRaw, "webauthn.create")
	if err != nil {
		return nil, err
	}
	if err := s.checkCeremonyBasics(cd, rpID, expectedOrigin, principalID, sessionID); err != nil {
		return nil, err
	}
	ad, err := parseAuthData(authDataRaw)
	if err != nil {
		return nil, err
	}
	rpHash := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(rpHash[:], ad.RPIDHash) != 1 {
		return nil, fmt.Errorf("%w: rpIdHash mismatch", ErrWebAuthnVerification)
	}
	if ad.Flags&flagUP == 0 || ad.Flags&flagUV == 0 {
		return nil, fmt.Errorf("%w: user presence/verification flags required", ErrWebAuthnVerification)
	}
	if ad.Flags&flagAT == 0 || len(ad.CredentialID) == 0 {
		return nil, fmt.Errorf("%w: attested credential data required", ErrWebAuthnVerification)
	}
	clientDataHash := sha256.Sum256(clientDataRaw)
	switch fmtStr {
	case "none":
		// No attestation signature to verify (accepted for none format).
	case "packed":
		stmt, _ := attMap["attStmt"].(map[any]any)
		if stmt == nil {
			return nil, fmt.Errorf("%w: packed attStmt missing", ErrWebAuthnVerification)
		}
		if _, hasX5c := stmt["x5c"]; hasX5c {
			return nil, fmt.Errorf("%w: packed x5c attestation not supported (self-attestation only)", ErrWebAuthnUnsupported)
		}
		sig, _ := stmt["sig"].([]byte)
		if len(sig) == 0 {
			return nil, fmt.Errorf("%w: packed sig missing", ErrWebAuthnVerification)
		}
		signed := append(append([]byte{}, authDataRaw...), clientDataHash[:]...)
		if err := verifyCOSESignature(ad.COSEKey, signed, sig); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: attestation fmt %q", ErrWebAuthnUnsupported, fmtStr)
	}

	label = strings.TrimSpace(label)
	if label == "" {
		label = "Passkey"
	}
	credentialID := b64url(ad.CredentialID)
	now := s.nowMs()
	var view *MFAEnrollmentView
	err = s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		if err := s.repairPrincipalScopeTx(ctx, tx, principalID, orgID); err != nil {
			return err
		}
		// Duplicate credential for this principal: replace (re-registration).
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET revoked_at_ms = ?
			WHERE principal_id = ? AND webauthn_credential_id = ? AND revoked_at_ms IS NULL`),
			now, principalID, credentialID); err != nil {
			return fmt.Errorf("auth: revoke duplicate passkey: %w", err)
		}
		id, err := s.insertMFARowTx(ctx, tx, principalID, orgID, FactorWebAuthn, label, ad.COSEKeyRaw, nil, credentialID, true, int64(ad.SignCount), now)
		if err != nil {
			return err
		}
		view = &MFAEnrollmentView{
			ID: id, PrincipalID: principalID, FactorKind: FactorWebAuthn,
			Label: label, Verified: true, CreatedAtMs: now, CredentialID: credentialID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_webauthn_registered", "mfa_enrollment", view.ID, `{}`)
	return view, nil
}

// AssertWebAuthn verifies an assertion and stamps step-up on success.
func (s *LocalService) AssertWebAuthn(ctx context.Context, principalID string, orgID *string, sessionID, rpID, expectedOrigin string, assertion WebAuthnAssertion) (*StepUpResult, error) {
	if !s.mfaConfigured() {
		return nil, ErrMFANotConfigured
	}
	credID := strings.TrimSpace(assertion.CredentialID)
	if credID == "" {
		return nil, fmt.Errorf("%w: credential_id required", ErrWebAuthnVerification)
	}
	authDataRaw, err := decodeB64url(assertion.AuthenticatorData)
	if err != nil {
		return nil, fmt.Errorf("%w: authenticatorData encoding", ErrWebAuthnVerification)
	}
	clientDataRaw, err := decodeB64url(assertion.ClientDataJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: clientDataJSON encoding", ErrWebAuthnVerification)
	}
	signature, err := decodeB64url(assertion.Signature)
	if err != nil {
		return nil, fmt.Errorf("%w: signature encoding", ErrWebAuthnVerification)
	}
	cd, err := parseClientData(clientDataRaw, "webauthn.get")
	if err != nil {
		return nil, err
	}
	if err := s.checkCeremonyBasics(cd, rpID, expectedOrigin, principalID, sessionID); err != nil {
		return nil, err
	}
	ad, err := parseAuthData(authDataRaw)
	if err != nil {
		return nil, err
	}
	rpHash := sha256.Sum256([]byte(rpID))
	if subtle.ConstantTimeCompare(rpHash[:], ad.RPIDHash) != 1 {
		return nil, fmt.Errorf("%w: rpIdHash mismatch", ErrWebAuthnVerification)
	}
	if ad.Flags&flagUP == 0 || ad.Flags&flagUV == 0 {
		return nil, fmt.Errorf("%w: user presence/verification flags required", ErrWebAuthnVerification)
	}

	now := s.nowMs()
	err = s.withMFATx(ctx, orgID, func(tx *sql.Tx) error {
		q := port.Rebind(s.dialect, `SELECT `+mfaColumns+` FROM mfa_enrollments
			WHERE principal_id = ? AND webauthn_credential_id = ? AND revoked_at_ms IS NULL AND verified = `+port.BoolExpr(s.dialect, true)+`
			ORDER BY created_at_ms DESC LIMIT 1`)
		row, err := scanMFARow(tx.QueryRowContext(ctx, q, principalID, credID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMFAEnrollmentGone
		}
		if err != nil {
			return fmt.Errorf("auth: load passkey: %w", err)
		}
		coseAny, _, derr := decodeCBOR(row.Sealed)
		if derr != nil {
			return fmt.Errorf("%w: stored COSE key decode: %v", ErrWebAuthnVerification, derr)
		}
		coseMap, ok := coseAny.(map[any]any)
		if !ok {
			return fmt.Errorf("%w: stored COSE key is not a map", ErrWebAuthnVerification)
		}
		clientDataHash := sha256.Sum256(clientDataRaw)
		signed := append(append([]byte{}, authDataRaw...), clientDataHash[:]...)
		if err := verifyCOSESignature(coseMap, signed, signature); err != nil {
			return err
		}
		// Monotonic counter: authenticators without counters report 0/0.
		if int64(ad.SignCount) > 0 || row.SignCount > 0 {
			if int64(ad.SignCount) <= row.SignCount {
				return fmt.Errorf("%w: signature counter rollback", ErrWebAuthnVerification)
			}
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE mfa_enrollments SET sign_count = ?, last_used_at_ms = ? WHERE id = ?`),
			int64(ad.SignCount), now, row.ID); err != nil {
			return fmt.Errorf("auth: update passkey sign count: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) != "" {
		if err := s.MarkStepUp(ctx, sessionID, orgID); err != nil {
			return nil, err
		}
	}
	token, exp, err := s.MintStepUpToken(principalID, sessionID, now)
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, orgID, "PRINCIPAL", principalID, "auth.mfa_webauthn_asserted", "principal", principalID, `{}`)
	return &StepUpResult{StepUpToken: token, StepUpExpiresAtMs: exp, SessionID: sessionID}, nil
}
