package provider

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestGetProbeCandidatesCanonicalStatusPostgres verifies on real PostgreSQL
// (temporary pg_temp tables, single connection) that GetProbeCandidates aligns
// its canonical resolution and disabled-canonical gate with the main candidate
// query: a disabled (soft-deleted) canonical never enters the no-candidate
// probe set, whether linked via mo.canonical_id, via the offer's active alias,
// or matched through lower(mc.canonical_name) = $1. It also pins the two
// deliberate differences: mnm.standardized_name now matches (aligned with the
// main query) and the shared boundary — an offer with canonical_id NULL whose
// standardized_name points only at a disabled canonical — still passes because
// the shared fallback subquery excludes disabled canonicals before the status
// gate, leaving mc NULL (same behavior as the main query; registered, not
// changed by this slice).
func TestGetProbeCandidatesCanonicalStatusPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required")
	}
	if currentCandidateEgressGate() != nil {
		t.Skip("candidate egress gate installed by another test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(ctx, `
		CREATE TEMP TABLE providers (
			id bigint PRIMARY KEY,
			tenant_id text NOT NULL,
			enabled boolean NOT NULL DEFAULT TRUE,
			manual_disabled boolean NOT NULL DEFAULT FALSE,
			base_url text,
			protocol text,
			kind text,
			category text,
			egress_profile text,
			proxy_subscription_id bigint,
			code text,
			catalog_code text
		);
		CREATE TEMP TABLE credentials (
			id bigint PRIMARY KEY,
			provider_id bigint NOT NULL,
			status text NOT NULL DEFAULT 'active',
			lifecycle_status text NOT NULL DEFAULT 'active',
			manual_disabled boolean NOT NULL DEFAULT FALSE,
			quota_state text NOT NULL DEFAULT 'ok'
		);
		CREATE TEMP TABLE models_canonical (
			id bigint PRIMARY KEY,
			canonical_name text NOT NULL,
			status text NOT NULL DEFAULT 'active',
			residency text
		);
		CREATE TEMP TABLE model_aliases (
			canonical_id bigint,
			raw_name text,
			status text,
			client_profiles text[]
		);
		CREATE TEMP TABLE model_name_mapping (
			raw_model_name text,
			standardized_name text
		);
		CREATE TEMP TABLE model_offers (
			credential_id bigint NOT NULL,
			raw_model_name text NOT NULL,
			outbound_model_name text,
			billing_mode text,
			canonical_id bigint,
			canonical_raw_name text,
			standardized_name text,
			unavailable_reason text
		);
	`); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec(ctx, `
		INSERT INTO providers (id, tenant_id, base_url, protocol, kind, code) VALUES
			(1, 'default', 'https://api.example.com', 'openai', 'cloud', 'probe-prov');
		INSERT INTO credentials (id, provider_id) VALUES
			(101, 1), (102, 1), (103, 1), (104, 1), (105, 1), (106, 1), (107, 1), (108, 1), (109, 1), (110, 1);
		INSERT INTO models_canonical (id, canonical_name, status, residency) VALUES
			(1, 'probe-active-model', 'active', 'local'),
			(2, 'probe-disabled-model', 'disabled', 'public'),
			(3, 'probe-disabled-legacy', 'disabled', 'public'),
			(4, 'probe-fallback-active', 'active', 'public'),
			(5, 'probe-disabled-alias', 'disabled', 'public'),
			(6, 'probe-mapped-model', 'active', 'public'),
			(7, 'probe-deprecated-model', 'deprecated', 'public'),
			(8, 'probe-alias-disabled-min', 'disabled', 'public'),
			(9, 'probe-alias-active-other', 'active', 'public');
		INSERT INTO model_offers (credential_id, raw_model_name, canonical_id, canonical_raw_name, standardized_name) VALUES
			(101, 'probe-active-model', 1, 'probe-active-model', 'probe-active-model'),
			(102, 'probe-disabled-model', 2, 'probe-disabled-model', 'probe-disabled-model'),
			(103, 'probe-disabled-legacy-legacy', NULL, 'probe-disabled-legacy-legacy', 'probe-disabled-legacy'),
			(104, 'probe-fallback-active-legacy', NULL, 'probe-fallback-active-legacy', 'probe-fallback-active'),
			(105, 'probe-alias-disabled-raw', NULL, 'probe-alias-disabled-raw', 'no-match-here'),
			(106, 'probe-map-legacy', NULL, 'probe-map-legacy', NULL),
			(107, 'probe-deprecated-model', 7, 'probe-deprecated-model', 'probe-deprecated-model'),
			(108, 'probe-raw-disabled-other', 2, 'probe-raw-disabled-other', 'probe-raw-disabled-other'),
			(109, 'probe-raw-active-other', 1, 'probe-raw-active-other', 'probe-raw-active-other'),
			(110, 'probe-multi-alias-raw', NULL, 'probe-multi-alias-raw', 'no-match-multi');
		INSERT INTO model_aliases (canonical_id, raw_name, status, client_profiles) VALUES
			(5, 'probe-alias-disabled-raw', 'active', NULL),
			(8, 'probe-multi-alias-raw', 'active', NULL),
			(9, 'probe-multi-alias-raw', 'active', NULL);
		INSERT INTO model_name_mapping (raw_model_name, standardized_name) VALUES
			('probe-map-legacy', 'probe-mapped-model');
	`); err != nil {
		t.Fatal(err)
	}

	client := &Client{dbPool: db}
	probe := func(model string) map[int]Candidate {
		t.Helper()
		cands, err := client.GetProbeCandidates(ctx, model, "", "default")
		if err != nil {
			t.Fatalf("GetProbeCandidates(%q): %v", model, err)
		}
		got := make(map[int]Candidate, len(cands))
		for _, c := range cands {
			got[c.CredentialID] = c
		}
		return got
	}

	// Active canonical: matched by canonical_raw_name (101) and by
	// lower(mc.canonical_name) = $1 (109).
	got := probe("probe-active-model")
	if _, ok := got[101]; !ok {
		t.Fatalf("active canonical offer 101 missing from probe set: %v", got)
	}
	if c, ok := got[109]; !ok || c.Residency != "local" {
		t.Fatalf("active canonical-name match 109 = (%+v,%v), want present with residency local", c, ok)
	}

	// Disabled canonical: direct canonical_id (102) and canonical-name arm
	// (108) must be excluded; disabled legacy fallback (103) is the shared
	// boundary and stays present (documented above).
	got = probe("probe-disabled-model")
	if _, ok := got[102]; ok {
		t.Fatalf("disabled canonical offer 102 must not be probed: %+v", got[102])
	}
	if _, ok := got[108]; ok {
		t.Fatalf("disabled canonical offer 108 (canonical-name arm) must not be probed: %+v", got[108])
	}
	got = probe("probe-disabled-legacy")
	if _, ok := got[103]; !ok {
		t.Fatalf("shared-boundary legacy offer 103 = %v, want present (same boundary as main query)", got)
	}

	// Active canonical via standardized_name fallback join.
	got = probe("probe-fallback-active")
	if _, ok := got[104]; !ok {
		t.Fatalf("active fallback offer 104 missing from probe set: %v", got)
	}

	// Offer whose canonical_id is NULL but whose offer alias resolves to a
	// disabled canonical must be excluded (old probe join left mc NULL and
	// let it through).
	got = probe("probe-alias-disabled-raw")
	if _, ok := got[105]; ok {
		t.Fatalf("alias-to-disabled-canonical offer 105 must not be probed: %+v", got[105])
	}

	// Multiple active aliases on the same raw_name: one points at a disabled
	// canonical with the smaller id (8) and one at an active canonical (9).
	// Alias resolution must prefer the non-disabled canonical, otherwise the
	// deterministic LIMIT 1 would wrongly drop offer 110 (the main query's
	// row expansion keeps it via the active alias row).
	got = probe("probe-multi-alias-raw")
	if _, ok := got[110]; !ok {
		t.Fatalf("multi-alias offer 110 (min-id alias disabled, other active) missing from probe set: %v", got)
	}

	// mnm.standardized_name match arm (aligned with main query; behavior
	// increment for the probe path).
	got = probe("probe-mapped-model")
	if _, ok := got[106]; !ok {
		t.Fatalf("mnm-mapped offer 106 missing from probe set: %v", got)
	}

	// Deprecated canonical is allowed by the shared gate (only disabled is
	// excluded), mirroring the main query.
	got = probe("probe-deprecated-model")
	if _, ok := got[107]; !ok {
		t.Fatalf("deprecated canonical offer 107 missing from probe set: %v", got)
	}
}

func TestGetProbeCandidatesCanonicalStatusSourceGate(t *testing.T) {
	src := readProviderFile(t, "client.go")
	fnAt := strings.Index(src, "func (c *Client) GetProbeCandidates(")
	if fnAt < 0 {
		t.Fatal("GetProbeCandidates not found")
	}
	rest := src[fnAt+len("func (c *Client) GetProbeCandidates("):]
	nextAt := strings.Index(rest, "\nfunc ")
	body := src[fnAt:]
	if nextAt >= 0 {
		body = src[fnAt : fnAt+len("func (c *Client) GetProbeCandidates(")+nextAt]
	}
	for _, want := range []string{
		"AND COALESCE(mc.status, 'active') != 'disabled'",
		"model_name_mapping mnm",
		"OR mnm.standardized_name = $1",
		"OR lower(mc.canonical_name) = $1",
		"COALESCE(\n\t\t\tmo.canonical_id,",
		"SELECT ma.canonical_id FROM model_aliases ma",
		"LEFT JOIN models_canonical mca ON mca.id = ma.canonical_id",
		"AND COALESCE(ma.status, 'active') = 'active'",
		"SELECT mc2.id FROM models_canonical mc2",
		"WHERE mc2.canonical_name = mo.standardized_name",
		"ORDER BY (COALESCE(mca.status, 'active') = 'disabled'), ma.canonical_id",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GetProbeCandidates SQL missing alignment marker %q", want)
		}
	}
	if strings.Contains(body, "LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id") {
		t.Error("GetProbeCandidates must not use the bare mo.canonical_id join (drops alias/standardized_name canonical resolution)")
	}
}
