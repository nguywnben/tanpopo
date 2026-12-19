// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package jcs

import (
	"errors"
	"math"
	"strings"
	"testing"
)

// RFC 8785 Appendix B-style vectors plus edge cases. Expected outputs
// were frozen after verifying byte-identical agreement with the
// pre-existing audit-package canonicalizer.
var canonicalVectors = []struct{ in, want string }{
	{`{"numbers":[333333333.33333329,1E30,4.50,2e-3,0.000000000000000000000000001]}`,
		`{"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27]}`},
	{"{\"€\":\"Euro Sign\",\"�\":\"Replacement\",\"𐀀\":\"Linear B\"}",
		"{\"€\":\"Euro Sign\",\"𐀀\":\"Linear B\",\"�\":\"Replacement\"}"},
	{`{"b":1,"a":2,"10":3,"2":4}`, `{"10":3,"2":4,"a":2,"b":1}`},
	{`[true,false,null,[],{}]`, `[true,false,null,[],{}]`},
	{`{"s":"quote\" backslash\\ tab\t nl\n cr\r bs\b ff\f slash/ <>&"}`,
		`{"s":"quote\" backslash\\ tab\t nl\n cr\r bs\b ff\f slash/ <>&"}`},
	{"{\"unicode\":\"héllo→𝄞\",\"esc\":\"\\u0000\\u001f\"}",
		"{\"esc\":\"\\u0000\\u001f\",\"unicode\":\"héllo→𝄞\"}"},
	{`[0,-0,1,-1,1.5,-1.5,1e21,1e-7,123456789012345680000,9007199254740993,5e-324,1.7976931348623157e308]`,
		`[0,0,1,-1,1.5,-1.5,1e+21,1e-7,123456789012345680000,9007199254740992,5e-324,1.7976931348623157e+308]`},
	{`{"nested":{"z":[3,2,1],"a":{"b":null}}}`, `{"nested":{"a":{"b":null},"z":[3,2,1]}}`},
	{`"just a string"`, `"just a string"`},
	{`123`, `123`},
	{`true`, `true`},
	{`null`, `null`},
	{`[]`, `[]`},
	{`{}`, `{}`},
	{`{"":"empty key","a":""}`, `{"":"empty key","a":""}`},
	{`{"big":123456789012345678901234567890}`, `{"big":1.2345678901234568e+29}`},
	{`[1e-6,1e-5,0.000123,1000000000000000000000]`, `[0.000001,0.00001,0.000123,1e+21]`},
}

func TestCanonicalizeJSONVectors(t *testing.T) {
	t.Parallel()
	for _, v := range canonicalVectors {
		got, err := CanonicalizeJSON([]byte(v.in))
		if err != nil {
			t.Errorf("CanonicalizeJSON(%q): %v", v.in, err)
			continue
		}
		if string(got) != v.want {
			t.Errorf("CanonicalizeJSON(%q) = %s, want %s", v.in, got, v.want)
		}
	}
}

func TestCanonicalizeJSONInvalid(t *testing.T) {
	t.Parallel()
	invalid := []string{
		``, `   `, `{`, `[1,]`, `{"a":}`, `tru`, `{"a":1} {"b":2}`, `{"a":1} garbage`,
		`[1e999]`, // float64 range overflow -> non-finite, rejected
		`'single'`,
	}
	for _, in := range invalid {
		if _, err := CanonicalizeJSON([]byte(in)); !errors.Is(err, ErrInvalidCanonicalJSON) {
			t.Errorf("CanonicalizeJSON(%q) err = %v, want ErrInvalidCanonicalJSON", in, err)
		}
	}
	if _, err := CanonicalizeJSON([]byte{0xff, 0xfe}); !errors.Is(err, ErrInvalidCanonicalJSON) {
		t.Errorf("invalid UTF-8 err = %v, want ErrInvalidCanonicalJSON", err)
	}
}

func TestCanonicalizeValueTypes(t *testing.T) {
	t.Parallel()
	got, err := CanonicalizeValue(map[string]any{
		"z": []any{int64(-9007199254740993), uint64(42), 1.5, true, nil, "x"},
		"a": int(7),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":7,"z":[-9007199254740992,42,1.5,true,null,"x"]}`
	if string(got) != want {
		t.Fatalf("CanonicalizeValue = %s, want %s", got, want)
	}
	if _, err := CanonicalizeValue(math.NaN()); !errors.Is(err, ErrInvalidCanonicalJSON) {
		t.Fatalf("NaN err = %v, want ErrInvalidCanonicalJSON", err)
	}
	if _, err := CanonicalizeValue(math.Inf(1)); !errors.Is(err, ErrInvalidCanonicalJSON) {
		t.Fatalf("+Inf err = %v, want ErrInvalidCanonicalJSON", err)
	}
	if _, err := CanonicalizeValue("\xff\xfe"); !errors.Is(err, ErrInvalidCanonicalJSON) {
		t.Fatalf("invalid UTF-8 string err = %v, want ErrInvalidCanonicalJSON", err)
	}
}

func TestCompareUTF16Ordering(t *testing.T) {
	t.Parallel()
	// UTF-16 code-unit order: U+20AC (€) < U+10000 (surrogate pair
	// D800 DC00) < U+FFFD (�), which differs from code-point order.
	if CompareUTF16("€", "𐀀") >= 0 {
		t.Fatal("€ must sort before U+10000 in UTF-16 order")
	}
	if CompareUTF16("𐀀", "�") >= 0 {
		t.Fatal("U+10000 (D800…) must sort before U+FFFD in UTF-16 order")
	}
	if CompareUTF16("abc", "abc") != 0 || CompareUTF16("ab", "abc") >= 0 ||
		CompareUTF16("b", "a") <= 0 {
		t.Fatal("basic ordering broken")
	}
}

func TestCanonicalizeDeterministicAndWhitespaceInsensitive(t *testing.T) {
	t.Parallel()
	a, err := CanonicalizeJSON([]byte(" { \"b\" : [ 1 , 2 ] , \"a\" : { } } "))
	if err != nil {
		t.Fatal(err)
	}
	b, err := CanonicalizeJSON([]byte(`{"a":{},"b":[1,2]}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) || !strings.HasPrefix(string(a), `{"a":`) {
		t.Fatalf("whitespace variants differ: %s vs %s", a, b)
	}
}
