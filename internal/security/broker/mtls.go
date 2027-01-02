// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// ErrInvalidMTLSClientCert indicates an MTLS_CLIENT_CERT secret whose
// certificate and private key do not form a matching pair (TP-IMP-0061,
// AC-013-03).
var ErrInvalidMTLSClientCert = errors.New("broker: invalid mTLS client certificate pair")

// mtlsPayload is the canonical JSON encoding of an MTLS_CLIENT_CERT secret.
type mtlsPayload struct {
	CertificatePEM string `json:"certificate_pem"`
	PrivateKeyPEM  string `json:"private_key_pem"`
}

// ParseMTLSClientCert validates and parses an MTLS_CLIENT_CERT secret value
// into a TLS client certificate. Accepted encodings: a JSON object with
// certificate_pem/private_key_pem fields, or a raw PEM bundle containing
// both a CERTIFICATE block and a PRIVATE KEY block. The returned fingerprint
// is the SHA-256 of the leaf DER and is safe to use as a pool fence key.
func ParseMTLSClientCert(plaintext []byte) (tls.Certificate, string, error) {
	certPEM, keyPEM, err := extractMTLSPair(plaintext)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("%w: %v", ErrInvalidMTLSClientCert, err)
	}
	if len(cert.Certificate) == 0 {
		return tls.Certificate{}, "", fmt.Errorf("%w: empty certificate chain", ErrInvalidMTLSClientCert)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("%w: unparseable leaf certificate", ErrInvalidMTLSClientCert)
	}
	cert.Leaf = leaf
	sum := sha256.Sum256(cert.Certificate[0])
	return cert, hex.EncodeToString(sum[:]), nil
}

func extractMTLSPair(plaintext []byte) (string, string, error) {
	trimmed := strings.TrimSpace(string(plaintext))
	if trimmed == "" {
		return "", "", fmt.Errorf("%w: empty secret", ErrInvalidMTLSClientCert)
	}
	if strings.HasPrefix(trimmed, "{") {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &raw); err == nil {
			var payload mtlsPayload
			if v, ok := raw["certificate_pem"]; ok {
				_ = json.Unmarshal(v, &payload.CertificatePEM)
			}
			if v, ok := raw["cert_pem"]; ok && payload.CertificatePEM == "" {
				_ = json.Unmarshal(v, &payload.CertificatePEM)
			}
			if v, ok := raw["certificate"]; ok && payload.CertificatePEM == "" {
				_ = json.Unmarshal(v, &payload.CertificatePEM)
			}
			if v, ok := raw["private_key_pem"]; ok {
				_ = json.Unmarshal(v, &payload.PrivateKeyPEM)
			}
			if v, ok := raw["key_pem"]; ok && payload.PrivateKeyPEM == "" {
				_ = json.Unmarshal(v, &payload.PrivateKeyPEM)
			}
			if v, ok := raw["private_key"]; ok && payload.PrivateKeyPEM == "" {
				_ = json.Unmarshal(v, &payload.PrivateKeyPEM)
			}
			if strings.TrimSpace(payload.CertificatePEM) == "" || strings.TrimSpace(payload.PrivateKeyPEM) == "" {
				return "", "", fmt.Errorf("%w: JSON payload requires certificate_pem and private_key_pem", ErrInvalidMTLSClientCert)
			}
			return payload.CertificatePEM, payload.PrivateKeyPEM, nil
		}
	}
	// Raw PEM bundle: X509KeyPair scans both block types from one buffer.
	var certBlock, keyBlock bool
	rest := []byte(trimmed)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case "CERTIFICATE":
			certBlock = true
		case "PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY":
			keyBlock = true
		}
	}
	if !certBlock || !keyBlock {
		return "", "", fmt.Errorf("%w: PEM bundle requires CERTIFICATE and PRIVATE KEY blocks", ErrInvalidMTLSClientCert)
	}
	return trimmed, trimmed, nil
}

// mtlsEgressError renders an invalid-pair failure as a fail-closed broker error.
func mtlsEgressError(err error) error {
	return &egress.Error{
		HTTPStatus: http.StatusBadRequest,
		Code:       "mtls_client_cert_invalid",
		Message:    "mTLS client certificate and private key do not form a matching pair",
		Err:        err,
	}
}
