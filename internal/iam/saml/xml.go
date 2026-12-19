// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Minimal prefix-preserving XML DOM parser + Exclusive C14N
// canonicalizer (W3C REC xml-exc-c14n) sufficient for hardened SAML
// 2.0 assertion signature verification. Security posture is
// fail-closed: DOCTYPE/ENTITY, comments, and processing instructions
// are rejected outright (XXE + comment-injection defense, SEC-T04-03).
package saml

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

const (
	nsSAMLProtocol  = "urn:oasis:names:tc:SAML:2.0:protocol"
	nsSAMLAssertion = "urn:oasis:names:tc:SAML:2.0:assertion"
	nsXMLDSig       = "http://www.w3.org/2000/09/xmldsig#"
	nsXML           = "http://www.w3.org/XML/1998/namespace"
)

type xmlNode struct {
	isText   bool
	text     string
	prefix   string
	local    string
	nsURI    string
	attrs    []xmlAttr
	children []*xmlNode
	parent   *xmlNode
	decls    map[string]string // xmlns decls declared on this element (prefix->URI, "" for default)
}

type xmlAttr struct {
	prefix string
	local  string
	nsURI  string
	value  string
}

func (n *xmlNode) attr(local string) (string, bool) {
	for _, a := range n.attrs {
		if a.local == local && a.prefix == "" {
			return a.value, true
		}
	}
	return "", false
}

func (n *xmlNode) elementsByLocal(local, nsURI string) []*xmlNode {
	var out []*xmlNode
	var walk func(*xmlNode)
	walk = func(x *xmlNode) {
		if x.isText {
			return
		}
		if x.local == local && (nsURI == "" || x.nsURI == nsURI) {
			out = append(out, x)
		}
		for _, c := range x.children {
			walk(c)
		}
	}
	walk(n)
	return out
}

func (n *xmlNode) textContent() string {
	if n.isText {
		return n.text
	}
	var sb strings.Builder
	for _, c := range n.children {
		sb.WriteString(c.textContent())
	}
	return sb.String()
}

type xmlParser struct {
	data  []byte
	pos   int
	depth int
}

// maxXMLDepth bounds element nesting so a hostile document cannot drive
// unbounded recursion in parse/canonicalize/textContent (TP-IMP-0060
// review remediation).
const maxXMLDepth = 64

var predefinedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": `"`, "apos": "'",
}

// rejectDangerousMarkup pre-scans raw bytes for DTD/comment/PI constructs.
func rejectDangerousMarkup(data []byte) error {
	lower := bytes.ToLower(data)
	for _, needle := range []string{"<!doctype", "<!entity", "<!element", "<!attlist", "<!--"} {
		if bytes.Contains(lower, []byte(needle)) {
			return fmt.Errorf("forbidden markup %q present", needle)
		}
	}
	// Any "<!" that is not a CDATA section start is forbidden.
	for i := 0; i+1 < len(data); i++ {
		if data[i] == '<' && data[i+1] == '!' {
			if i+8 <= len(data) && string(data[i:i+9]) == "<![CDATA[" {
				i += 8
				continue
			}
			return fmt.Errorf("forbidden markup declaration present")
		}
	}
	// Processing instructions: only an optional leading <?xml ...?> declaration.
	offset := 0
	for offset < len(data) && (data[offset] == ' ' || data[offset] == '\t' || data[offset] == '\n' || data[offset] == '\r') {
		offset++
	}
	rest := data[offset:]
	if idx := bytes.Index(rest, []byte("<?")); idx >= 0 {
		isDecl := idx == 0 && (bytes.HasPrefix(rest, []byte("<?xml ")) || bytes.HasPrefix(rest, []byte("<?xml?")) || bytes.HasPrefix(rest, []byte("<?xml\t")) || bytes.HasPrefix(rest, []byte("<?xml\n")) || bytes.HasPrefix(rest, []byte("<?xml\r")))
		if !isDecl {
			return fmt.Errorf("processing instructions are forbidden in SAML responses")
		}
		end := bytes.Index(rest, []byte("?>"))
		if end < 0 {
			return fmt.Errorf("unterminated XML declaration")
		}
		if bytes.Index(rest[end+2:], []byte("<?")) >= 0 {
			return fmt.Errorf("processing instructions are forbidden in SAML responses")
		}
	}
	return nil
}

func parseXMLDocument(data []byte) (*xmlNode, error) {
	if err := rejectDangerousMarkup(data); err != nil {
		return nil, err
	}
	p := &xmlParser{data: data}
	p.skipSpace()
	if p.hasPrefix("<?xml") {
		end := bytes.Index(p.data[p.pos:], []byte("?>"))
		if end < 0 {
			return nil, fmt.Errorf("unterminated XML declaration")
		}
		p.pos += end + 2
	}
	root, err := p.parseElement(nil, map[string]string{"xml": nsXML})
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.pos != len(p.data) {
		return nil, fmt.Errorf("trailing content after root element")
	}
	return root, nil
}

func (p *xmlParser) hasPrefix(s string) bool {
	return p.pos+len(s) <= len(p.data) && string(p.data[p.pos:p.pos+len(s)]) == s
}

func (p *xmlParser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func isNameStart(c byte) bool {
	return c == '_' || c == ':' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}
func isNameChar(c byte) bool {
	return isNameStart(c) || (c >= '0' && c <= '9') || c == '-' || c == '.'
}

func (p *xmlParser) parseName() (string, error) {
	start := p.pos
	if p.pos >= len(p.data) || !isNameStart(p.data[p.pos]) {
		return "", fmt.Errorf("expected XML name at offset %d", p.pos)
	}
	for p.pos < len(p.data) && isNameChar(p.data[p.pos]) {
		p.pos++
	}
	return string(p.data[start:p.pos]), nil
}

func splitQName(qname string) (prefix, local string) {
	if i := strings.IndexByte(qname, ':'); i >= 0 {
		return qname[:i], qname[i+1:]
	}
	return "", qname
}

func (p *xmlParser) parseElement(parent *xmlNode, scope map[string]string) (*xmlNode, error) {
	p.depth++
	if p.depth > maxXMLDepth {
		p.depth--
		return nil, fmt.Errorf("xml: element nesting exceeds %d depth bound", maxXMLDepth)
	}
	defer func() { p.depth-- }()
	p.skipSpace()
	if p.pos >= len(p.data) || p.data[p.pos] != '<' {
		return nil, fmt.Errorf("expected element start at offset %d", p.pos)
	}
	p.pos++
	qname, err := p.parseName()
	if err != nil {
		return nil, err
	}
	prefix, local := splitQName(qname)
	if local == "" || strings.Count(qname, ":") > 1 {
		return nil, fmt.Errorf("invalid qualified name %q", qname)
	}
	node := &xmlNode{prefix: prefix, local: local, parent: parent, decls: map[string]string{}}
	childScope := scope
	type rawAttr struct{ qname, value string }
	var rawAttrs []rawAttr
	selfClose := false
	for {
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated start tag %q", qname)
		}
		if p.hasPrefix("/>") {
			p.pos += 2
			selfClose = true
			break
		}
		if p.data[p.pos] == '>' {
			p.pos++
			break
		}
		aname, err := p.parseName()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '=' {
			return nil, fmt.Errorf("expected '=' after attribute %q", aname)
		}
		p.pos++
		p.skipSpace()
		if p.pos >= len(p.data) || (p.data[p.pos] != '"' && p.data[p.pos] != '\'') {
			return nil, fmt.Errorf("expected quoted value for attribute %q", aname)
		}
		quote := p.data[p.pos]
		p.pos++
		valStart := p.pos
		for p.pos < len(p.data) && p.data[p.pos] != quote {
			if p.data[p.pos] == '<' {
				return nil, fmt.Errorf("unescaped '<' in attribute %q", aname)
			}
			p.pos++
		}
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated attribute %q", aname)
		}
		rawVal := string(p.data[valStart:p.pos])
		p.pos++
		decoded, err := decodeEntities(rawVal, true)
		if err != nil {
			return nil, err
		}
		rawAttrs = append(rawAttrs, rawAttr{aname, decoded})
	}
	// Namespace declarations first: they scope this element + descendants.
	needsScope := false
	for _, ra := range rawAttrs {
		if ra.qname == "xmlns" || strings.HasPrefix(ra.qname, "xmlns:") {
			needsScope = true
			break
		}
	}
	if needsScope {
		childScope = make(map[string]string, len(scope)+2)
		for k, v := range scope {
			childScope[k] = v
		}
	}
	seen := map[string]bool{}
	for _, ra := range rawAttrs {
		if ra.qname == "xmlns" {
			node.decls[""] = ra.value
			childScope[""] = ra.value
			continue
		}
		if strings.HasPrefix(ra.qname, "xmlns:") {
			pfx := ra.qname[len("xmlns:"):]
			if pfx == "xmlns" {
				return nil, fmt.Errorf("invalid namespace declaration %q", ra.qname)
			}
			node.decls[pfx] = ra.value
			childScope[pfx] = ra.value
			continue
		}
		apfx, alocal := splitQName(ra.qname)
		if strings.Count(ra.qname, ":") > 1 || alocal == "" {
			return nil, fmt.Errorf("invalid attribute name %q", ra.qname)
		}
		aURI := ""
		if apfx != "" {
			uri, ok := childScope[apfx]
			if !ok {
				return nil, fmt.Errorf("undeclared attribute prefix %q", apfx)
			}
			aURI = uri
		}
		key := aURI + "\x00" + alocal
		if seen[key] {
			return nil, fmt.Errorf("duplicate attribute %q", ra.qname)
		}
		seen[key] = true
		node.attrs = append(node.attrs, xmlAttr{prefix: apfx, local: alocal, nsURI: aURI, value: ra.value})
	}
	if prefix != "" {
		uri, ok := childScope[prefix]
		if !ok {
			return nil, fmt.Errorf("undeclared element prefix %q", prefix)
		}
		node.nsURI = uri
	} else {
		node.nsURI = childScope[""]
	}
	if selfClose {
		return node, nil
	}
	// Children until matching end tag.
	for {
		if p.pos >= len(p.data) {
			return nil, fmt.Errorf("unterminated element %q", qname)
		}
		if p.hasPrefix("</") {
			p.pos += 2
			ename, err := p.parseName()
			if err != nil {
				return nil, err
			}
			if ename != qname {
				return nil, fmt.Errorf("mismatched end tag %q for element %q", ename, qname)
			}
			p.skipSpace()
			if p.pos >= len(p.data) || p.data[p.pos] != '>' {
				return nil, fmt.Errorf("expected '>' to close %q", qname)
			}
			p.pos++
			return node, nil
		}
		if p.hasPrefix("<![CDATA[") {
			p.pos += len("<![CDATA[")
			end := bytes.Index(p.data[p.pos:], []byte("]]>"))
			if end < 0 {
				return nil, fmt.Errorf("unterminated CDATA section")
			}
			text := string(p.data[p.pos : p.pos+end])
			p.pos += end + len("]]>")
			node.children = append(node.children, &xmlNode{isText: true, text: normalizeLineEndings(text), parent: node})
			continue
		}
		if p.data[p.pos] == '<' {
			child, err := p.parseElement(node, childScope)
			if err != nil {
				return nil, err
			}
			node.children = append(node.children, child)
			continue
		}
		start := p.pos
		for p.pos < len(p.data) && p.data[p.pos] != '<' {
			p.pos++
		}
		// XML EOL normalization applies to literal source characters
		// BEFORE entity decoding, so a &#xD; character reference yields a
		// preserved CR (canonicalized back to &#xD;), never LF.
		rawText := normalizeLineEndings(string(p.data[start:p.pos]))
		decoded, err := decodeEntities(rawText, false)
		if err != nil {
			return nil, err
		}
		if decoded != "" {
			node.children = append(node.children, &xmlNode{isText: true, text: decoded, parent: node})
		}
	}
}

func normalizeLineEndings(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func decodeEntities(s string, inAttr bool) (string, error) {
	if !strings.Contains(s, "&") {
		if inAttr {
			s = strings.ReplaceAll(s, "\t", " ")
			s = strings.ReplaceAll(s, "\n", " ")
			s = strings.ReplaceAll(s, "\r", " ")
		}
		return s, nil
	}
	var sb strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '&' {
			if inAttr && (s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
				sb.WriteByte(' ')
			} else {
				sb.WriteByte(s[i])
			}
			i++
			continue
		}
		end := strings.IndexByte(s[i:], ';')
		if end < 0 {
			return "", fmt.Errorf("unterminated entity reference")
		}
		ent := s[i+1 : i+end]
		if v, ok := predefinedEntities[ent]; ok {
			sb.WriteString(v)
		} else if strings.HasPrefix(ent, "#x") || strings.HasPrefix(ent, "#X") {
			r, err := parseCharRef(ent[2:], 16)
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
		} else if strings.HasPrefix(ent, "#") {
			r, err := parseCharRef(ent[1:], 10)
			if err != nil {
				return "", err
			}
			sb.WriteRune(r)
		} else {
			return "", fmt.Errorf("forbidden entity reference &%s;", ent)
		}
		i += end + 1
	}
	return sb.String(), nil
}

func parseCharRef(s string, base int) (rune, error) {
	if s == "" {
		return 0, fmt.Errorf("empty character reference")
	}
	var v int
	for _, c := range s {
		v *= base
		switch {
		case c >= '0' && c <= '9':
			v += int(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			v += int(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			v += int(c-'A') + 10
		default:
			return 0, fmt.Errorf("invalid character reference &#%s;", s)
		}
		if v > 0x10FFFF {
			return 0, fmt.Errorf("character reference out of range")
		}
	}
	if v == 0 {
		return 0, fmt.Errorf("null character reference forbidden")
	}
	return rune(v), nil
}

// --- Exclusive C14N (REC xml-exc-c14n) --------------------------------------

// nsContextFor computes the already-rendered prefix->URI map inherited by
// node from its ancestors (excluding node itself), by simulating the
// exclusive-c14n rendering decisions along the ancestor chain.
func nsContextFor(node *xmlNode) map[string]string {
	var chain []*xmlNode
	for cur := node.parent; cur != nil; cur = cur.parent {
		chain = append(chain, cur)
	}
	rendered := map[string]string{}
	for i := len(chain) - 1; i >= 0; i-- {
		rendered = applyRendered(rendered, chain[i], false)
	}
	return rendered
}

// applyRendered returns the rendered map after rendering anc (visibly
// utilized prefixes only), starting from parentRendered.
func applyRendered(parentRendered map[string]string, anc *xmlNode, dropSignature bool) map[string]string {
	rendered := make(map[string]string, len(parentRendered))
	for k, v := range parentRendered {
		rendered[k] = v
	}
	for pfx, uri := range excNamespacesToRender(anc, rendered) {
		rendered[pfx] = uri
	}
	return rendered
}

// excNamespacesToRender computes visibly utilized namespace declarations
// that must be rendered at element elm given the ancestor rendered set.
func excNamespacesToRender(elm *xmlNode, rendered map[string]string) map[string]string {
	toRender := map[string]string{}
	utilized := map[string]string{}
	if elm.prefix == "" {
		if elm.nsURI != "" {
			utilized[""] = elm.nsURI
		} else if _, has := rendered[""]; has {
			utilized[""] = ""
		}
	} else if elm.prefix != "xml" {
		utilized[elm.prefix] = elm.nsURI
	}
	for _, a := range elm.attrs {
		if a.prefix != "" && a.prefix != "xml" {
			utilized[a.prefix] = a.nsURI
		}
	}
	for pfx, uri := range utilized {
		if cur, ok := rendered[pfx]; !ok || cur != uri {
			toRender[pfx] = uri
		}
	}
	return toRender
}

// canonicalize renders elm in Exclusive C14N form with elm as the apex
// node. Per the exclusive canonicalization spec, the apex renders every
// visibly utilized namespace declaration in scope (including declarations
// made on ancestors outside the canonicalized subtree, e.g. xmlns:ds on
// ds:Signature for a SignedInfo apex); ancestors outside the node-set do
// not count as "already rendered". When dropSignature is true, a direct
// child ds:Signature subtree is omitted (enveloped transform). The
// parentRendered parameter is retained for call-site compatibility and
// ignored at the apex.
func canonicalize(elm *xmlNode, parentRendered map[string]string, dropSignature bool) []byte {
	var sb strings.Builder
	renderCanonical(&sb, elm, map[string]string{}, dropSignature)
	return []byte(sb.String())
}

func isSignatureChild(parent, child *xmlNode) bool {
	return child.local == "Signature" && child.nsURI == nsXMLDSig
}

func renderCanonical(sb *strings.Builder, elm *xmlNode, parentRendered map[string]string, dropSignature bool) {
	toRender := excNamespacesToRender(elm, parentRendered)
	rendered := make(map[string]string, len(parentRendered))
	for k, v := range parentRendered {
		rendered[k] = v
	}
	for pfx, uri := range toRender {
		rendered[pfx] = uri
	}
	sb.WriteByte('<')
	if elm.prefix != "" {
		sb.WriteString(elm.prefix)
		sb.WriteByte(':')
	}
	sb.WriteString(elm.local)
	// Namespace declarations sorted by prefix; default ("") first.
	prefixes := make([]string, 0, len(toRender))
	for pfx := range toRender {
		prefixes = append(prefixes, pfx)
	}
	sort.Strings(prefixes) // "" sorts first lexicographically
	for _, pfx := range prefixes {
		sb.WriteString(" xmlns")
		if pfx != "" {
			sb.WriteByte(':')
			sb.WriteString(pfx)
		}
		sb.WriteString(`="`)
		sb.WriteString(escapeAttrValue(toRender[pfx]))
		sb.WriteByte('"')
	}
	// Attributes sorted by (namespace URI, local name).
	attrs := make([]xmlAttr, len(elm.attrs))
	copy(attrs, elm.attrs)
	sort.Slice(attrs, func(i, j int) bool {
		if attrs[i].nsURI != attrs[j].nsURI {
			return attrs[i].nsURI < attrs[j].nsURI
		}
		return attrs[i].local < attrs[j].local
	})
	for _, a := range attrs {
		sb.WriteByte(' ')
		if a.prefix != "" {
			sb.WriteString(a.prefix)
			sb.WriteByte(':')
		}
		sb.WriteString(a.local)
		sb.WriteString(`="`)
		sb.WriteString(escapeAttrValue(a.value))
		sb.WriteByte('"')
	}
	sb.WriteByte('>')
	for _, c := range elm.children {
		if c.isText {
			sb.WriteString(escapeText(c.text))
			continue
		}
		if dropSignature && isSignatureChild(elm, c) {
			continue
		}
		renderCanonical(sb, c, rendered, false)
	}
	sb.WriteString("</")
	if elm.prefix != "" {
		sb.WriteString(elm.prefix)
		sb.WriteByte(':')
	}
	sb.WriteString(elm.local)
	sb.WriteByte('>')
}

func escapeText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#xD;")
	return r.Replace(s)
}

func escapeAttrValue(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;", "\t", "&#x9;", "\n", "&#xA;", "\r", "&#xD;")
	return r.Replace(s)
}
