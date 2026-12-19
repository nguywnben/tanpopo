// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Assertion semantic extraction: Issuer, Subject/NameID (single,
// comment-free), bearer SubjectConfirmation, Conditions + Audience
// restrictions, AuthnStatement, and group AttributeStatement mapping.
package saml

import (
	"strings"
	"time"
)

func parseSAMLTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	return time.Parse("2006-01-02T15:04:05Z", s)
}

func extractAssertion(assertion *xmlNode, cfg VerifyConfig, now time.Time, skew time.Duration) (*Assertion, error) {
	out := &Assertion{Attributes: map[string][]string{}}
	if v, _ := assertion.attr("ID"); v != "" {
		out.AssertionID = v
	}
	if v, _ := assertion.attr("IssueInstant"); v != "" {
		if _, err := parseSAMLTime(v); err != nil {
			return nil, invalidf("invalid IssueInstant")
		}
	}
	issuers := directChildren(assertion, "Issuer", nsSAMLAssertion)
	if len(issuers) != 1 {
		return nil, invalidf("assertion must contain exactly one Issuer")
	}
	out.Issuer = strings.TrimSpace(issuers[0].textContent())
	if cfg.IssuerEntityID != "" && out.Issuer != cfg.IssuerEntityID {
		return nil, invalidf("assertion issuer does not match pinned IdP entity ID")
	}
	subjects := directChildren(assertion, "Subject", nsSAMLAssertion)
	if len(subjects) != 1 {
		return nil, invalidf("assertion must contain exactly one Subject")
	}
	nameIDs := subjects[0].elementsByLocal("NameID", nsSAMLAssertion)
	if len(nameIDs) != 1 {
		return nil, invalidf("subject must contain exactly one NameID")
	}
	out.NameID = strings.TrimSpace(nameIDs[0].textContent())
	if out.NameID == "" {
		return nil, invalidf("NameID is empty")
	}
	if f, ok := nameIDs[0].attr("Format"); ok {
		out.NameIDFormat = f
	}
	confirmations := subjects[0].elementsByLocal("SubjectConfirmation", nsSAMLAssertion)
	if len(confirmations) != 1 {
		return nil, invalidf("subject must contain exactly one SubjectConfirmation")
	}
	if m, _ := confirmations[0].attr("Method"); m != bearerMethodURI {
		return nil, invalidf("unsupported SubjectConfirmation method (bearer required)")
	}
	scd := directChildren(confirmations[0], "SubjectConfirmationData", nsSAMLAssertion)
	if len(scd) != 1 {
		return nil, invalidf("SubjectConfirmationData missing")
	}
	scd0 := scd[0]
	if recipient, _ := scd0.attr("Recipient"); recipient != cfg.ACSURL {
		return nil, invalidf("SubjectConfirmationData Recipient does not match ACS URL")
	}
	if inResp, _ := scd0.attr("InResponseTo"); inResp != "" {
		out.InResponseTo = inResp
	}
	if cfg.ExpectedInResponseTo != "" && out.InResponseTo != cfg.ExpectedInResponseTo {
		return nil, invalidf("SubjectConfirmationData InResponseTo mismatch")
	}
	if v, ok := scd0.attr("NotOnOrAfter"); ok {
		t, err := parseSAMLTime(v)
		if err != nil {
			return nil, invalidf("invalid SubjectConfirmationData NotOnOrAfter")
		}
		if !now.Before(t.Add(skew)) {
			return nil, invalidf("subject confirmation expired")
		}
	}
	if v, ok := scd0.attr("NotBefore"); ok {
		t, err := parseSAMLTime(v)
		if err != nil {
			return nil, invalidf("invalid SubjectConfirmationData NotBefore")
		}
		if now.Add(skew).Before(t) {
			return nil, invalidf("subject confirmation not yet valid")
		}
	}
	conditions := directChildren(assertion, "Conditions", nsSAMLAssertion)
	if len(conditions) != 1 {
		return nil, invalidf("assertion must contain exactly one Conditions element")
	}
	cond := conditions[0]
	conditionsNotOnOrAfter, ok := cond.attr("NotOnOrAfter")
	if !ok || strings.TrimSpace(conditionsNotOnOrAfter) == "" {
		return nil, invalidf("Conditions NotOnOrAfter is required")
	}
	condExpiry, err := parseSAMLTime(conditionsNotOnOrAfter)
	if err != nil {
		return nil, invalidf("invalid Conditions NotOnOrAfter")
	}
	if !now.Before(condExpiry.Add(skew)) {
		return nil, invalidf("assertion expired")
	}
	out.NotOnOrAfter = condExpiry
	if v, ok := cond.attr("NotBefore"); ok {
		t, err := parseSAMLTime(v)
		if err != nil {
			return nil, invalidf("invalid Conditions NotBefore")
		}
		if now.Add(skew).Before(t) {
			return nil, invalidf("assertion not yet valid")
		}
	}
	restrictions := directChildren(cond, "AudienceRestriction", nsSAMLAssertion)
	if len(restrictions) == 0 {
		return nil, invalidf("assertion lacks AudienceRestriction")
	}
	for _, r := range restrictions {
		audiences := directChildren(r, "Audience", nsSAMLAssertion)
		matched := false
		for _, a := range audiences {
			if strings.TrimSpace(a.textContent()) == cfg.SPEntityID {
				matched = true
				break
			}
		}
		if !matched {
			return nil, invalidf("assertion audience does not include this SP")
		}
	}
	for _, stmt := range directChildren(assertion, "AuthnStatement", nsSAMLAssertion) {
		if v, ok := stmt.attr("AuthnInstant"); ok && v != "" {
			if t, err := parseSAMLTime(v); err == nil {
				out.AuthnInstant = t
			}
		}
		if v, ok := stmt.attr("SessionIndex"); ok {
			out.SessionIndex = v
		}
	}
	groupNames := cfg.GroupsClaimNames
	if len(groupNames) == 0 {
		groupNames = DefaultGroupsClaimNames()
	}
	groupSet := map[string]bool{}
	for _, name := range groupNames {
		groupSet[name] = true
	}
	for _, stmt := range directChildren(assertion, "AttributeStatement", nsSAMLAssertion) {
		for _, attr := range directChildren(stmt, "Attribute", nsSAMLAssertion) {
			attrName, _ := attr.attr("Name")
			if attrName == "" {
				continue
			}
			var values []string
			for _, av := range directChildren(attr, "AttributeValue", nsSAMLAssertion) {
				values = append(values, strings.TrimSpace(av.textContent()))
			}
			if len(values) > 0 {
				out.Attributes[attrName] = values
			}
			if groupSet[attrName] {
				for _, v := range values {
					if v == "" || len(v) > maxSAMLGroupLen {
						continue
					}
					seen := false
					for _, g := range out.Groups {
						if g == v {
							seen = true
							break
						}
					}
					if !seen && len(out.Groups) < maxSAMLGroups {
						out.Groups = append(out.Groups, v)
					}
				}
			}
		}
	}
	return out, nil
}

func directChildren(n *xmlNode, local, nsURI string) []*xmlNode {
	var out []*xmlNode
	for _, c := range n.children {
		if c.isText {
			continue
		}
		if c.local == local && (nsURI == "" || c.nsURI == nsURI) {
			out = append(out, c)
		}
	}
	return out
}
