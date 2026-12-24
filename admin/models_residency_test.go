package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestValidModelResidencies_ClosedVocabulary(t *testing.T) {
	for _, want := range []string{"local", "domestic_cloud", "overseas", "unknown"} {
		if !validModelResidencies[want] {
			t.Errorf("residency %q must be accepted", want)
		}
	}
	for _, bad := range []string{"", "Local", "OVERSEAS", "domestic", "external", "境内"} {
		if validModelResidencies[bad] {
			t.Errorf("residency %q must not be in the raw map (normalize before lookup)", bad)
		}
	}
}

func TestNormalizeModelResidency(t *testing.T) {
	cases := []struct {
		raw   string
		want  string
		valid bool
	}{
		{"local", "local", true},
		{" LOCAL ", "local", true},
		{"Domestic_Cloud", "domestic_cloud", true},
		{"overseas", "overseas", true},
		{"unknown", "unknown", true},
		{"", "", false},
		{"  ", "", false},
		{"external", "", false},
		{"mars", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeModelResidency(tc.raw)
		if ok != tc.valid || got != tc.want {
			t.Errorf("normalizeModelResidency(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.valid)
		}
	}
}

// TestUpdateModelRejectsInvalidResidencyWithoutTouchingDB — validation must
// run before any SQL update, so an invalid PATCH is a clean 400 (no partial
// update of other fields, no DB dependency in this unit test).
func TestUpdateModelRejectsInvalidResidencyWithoutTouchingDB(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPatch, "/api/models/1",
		strings.NewReader(`{"display_name":"renamed","residency":"mars"}`))
	rec := httptest.NewRecorder()

	h.updateModel(rec, req, 1)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid residency") {
		t.Fatalf("body must explain the invalid residency, got %s", rec.Body.String())
	}
}

func TestCreateModelRejectsInvalidResidencyBeforeDB(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/models",
		strings.NewReader(`{"canonical_name":"x-model","residency":"mars"}`))
	rec := httptest.NewRecorder()

	h.createModel(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid residency") {
		t.Fatalf("body must explain the invalid residency, got %s", rec.Body.String())
	}
}

// Source pins: list/get/update must actually carry the residency column —
// adding a struct field alone is not enough (getModel builds an explicit map).
func TestModelHandlersPinResidencySQL(t *testing.T) {
	raw, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{
		"COALESCE(mc.residency, 'unknown')",
		"COALESCE(residency, 'unknown')",
		"\"residency\": m.Residency",
		"UPDATE models_canonical SET residency = $1 WHERE id = $2",
		"INSERT INTO models_canonical (canonical_name, display_name, modality, status, input_price_cny, output_price_cny, residency)",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("models.go missing residency wiring: %q", want)
		}
	}
}
