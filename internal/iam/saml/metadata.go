// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// IdP metadata parsing: extract signing certificates from SAML entity
// metadata documents (KeyDescriptor use="signing" or absent).
package saml

import (
	"crypto/x509"
	"encoding/base64"
	"strings"
)

const nsSAMLMetadata = "urn:oasis:names:tc:SAML:2.0:metadata"

// ParseMetadataSigningCerts extracts IdP signing certificates from a
// metadata document. Documents with DOCTYPE/entities/comments are
// rejected by the shared hardened parser.
func ParseMetadataSigningCerts(xmlBytes []byte) ([]*x509.Certificate, error) {
	if len(xmlBytes) > maxSAMLResponseBytes {
		return nil, invalidf("metadata document exceeds size bound")
	}
	root, err := parseXMLDocument(xmlBytes)
	if err != nil {
		return nil, invalidf("malformed metadata document")
	}
	var certs []*x509.Certificate
	descriptors := root.elementsByLocal("IDPSSODescriptor", nsSAMLMetadata)
	if len(descriptors) == 0 {
		// Lenient: some metadata documents nest descriptors differently;
		// fall back to any KeyDescriptor in the document.
		descriptors = []*xmlNode{root}
	}
	for _, desc := range descriptors {
		for _, kd := range desc.elementsByLocal("KeyDescriptor", nsSAMLMetadata) {
			if use, ok := kd.attr("use"); ok && use != "" && use != "signing" {
				continue
			}
			for _, xc := range kd.elementsByLocal("X509Certificate", nsXMLDSig) {
				b64 := strings.Join(strings.Fields(xc.textContent()), "")
				der, err := base64.StdEncoding.DecodeString(b64)
				if err != nil {
					continue
				}
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					continue
				}
				certs = append(certs, cert)
			}
		}
	}
	return certs, nil
}
