package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRound21NumericFractionRedaction pins R21-2: JSON number literals with a
// fractional or exponent part must still be checked against the numeric PII
// rules. The integer prefix of `13800138000.0` still matches the phone rule
// (`\b...\b` treats `.` as a boundary), so copying non-integer literals
// verbatim leaked the PII.
func TestRound21NumericFractionRedaction(t *testing.T) {
	r := NewRedactor(true)
	cases := []struct {
		name, in, leaked string
	}{
		{"bankcard_float", `{"card":4111111111111111.0}`, "4111111111111111"},
		{"phone_float", `{"phone":13800138000.0}`, "13800138000"},
		{"bankcard_fraction", `{"card":4111111111111111.25}`, "4111111111111111"},
		{"idcard_float", `{"id":110101199001011234.0}`, "110101199001011234"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := r.MaskJSONResult(tc.in)
			if !json.Valid([]byte(out)) {
				t.Fatalf("MaskJSONResult produced invalid JSON: %s", out)
			}
			if strings.Contains(out, tc.leaked) {
				t.Fatalf("numeric PII leaked: %s", out)
			}
			if !strings.Contains(out, `"card"`) && !strings.Contains(out, `"phone"`) && !strings.Contains(out, `"id"`) {
				t.Fatalf("key name was lost: %s", out)
			}
		})
	}
	// Non-sensitive decimals stay byte-identical (no format rewrite).
	plain := `{"z":1,"rate":0.123456789012345,"price":1.50}`
	if out := r.MaskJSONResult(plain); out != plain {
		t.Fatalf("non-sensitive decimal was rewritten: %s", out)
	}
	// The existing 20-digit integer fidelity contract is unchanged.
	big := `{"big":12345678901234567890.0}`
	if out := r.MaskJSONResult(big); out != big {
		t.Fatalf("20-digit literal was rewritten: %s", out)
	}
}

// TestRound21ForwardListNumericFractionRedaction pins the same rule on the
// resources/prompts forwarding path (json.Number goes through the same
// numeric PII helper).
func TestRound21ForwardListNumericFractionRedaction(t *testing.T) {
	r := NewRedactor(true)
	out := maskForwardListValue(json.Number("13800138000.0"), r)
	if s, ok := out.(string); !ok || !strings.Contains(s, "REDACTED") {
		t.Fatalf("forwarded decimal phone was not redacted: %#v", out)
	}
}
