// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine

import (
	"errors"
)

// TP-IMP-0077 (FEAT-054/BR-054-01, BRULE-026) rail sentinels.
//
// Classification-mode validation (SPECULATIVE_PARALLEL / FAIL_OPEN
// submission against a CONFIDENTIALITY_BLOCKING, SECRET_LEAK_PREVENTION
// or PII_REDACTION class) lives in
// guardrail.ClassificationPolicy.Validate, because the policies
// schema has no classification or speculative-parallel field. In this
// package the corresponding AC-054-03 child-downgrade invariant is
// the merge.go monotonicity rule: a child GUARDRAIL policy (or hook)
// cannot weaken an ancestor FAIL_CLOSED rail to FAIL_OPEN. Those
// returns multi-wrap this sentinel alongside
// ErrPolicyRelaxationForbidden so callers can distinguish rail
// downgrades from generic relaxation. Cross-type isolation is
// preserved (TP-0019): a FAIL_OPEN guardrail under a non-guardrail
// FAIL_CLOSED ancestor remains allowed.
var (
	ErrGuardrailRailMustCompletePreEgress = errors.New("policy: confidentiality_rail_must_complete_pre_egress")
	ErrGuardrailPolicyCeilingViolation    = errors.New("policy: policy_ceiling_violation")
)
