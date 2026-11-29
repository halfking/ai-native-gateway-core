package provider

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pashagolub/pgxmock/v4"
)

// (2026-11-29) A6 wired mo._mc_family into the candidate row but bound it to
// &cand.ModelFamily — a plain string. The column comes from a LEFT JOIN, so it
// is SQL NULL for any offer that resolves to no canonical row or to a
// canonical row without a family. pgx refuses that scan, and ONE bad row
// fails the WHOLE candidate query: on 211 the only two such canonical rows
// (glm-asr, minimax-asr-1.0) made every request for them die with
// routing_database_error / HTTP 500 from the moment the column shipped.
//
// Three gates, in this package's convention:
//   - a binding gate: the scan destination for the family column must be a
//     nil-able *string, never the string field itself;
//   - a behaviour gate (pgxmock): NULL through that destination is nil;
//   - a behaviour gate (real db): NULL and non-NULL both scan through that
//     destination, and the plain-string destination really rejects NULL —
//     pgxmock diverges from real pgx on both halves (it cannot scan a non-NULL
//     into a pointer-to-pointer, and it does NOT reject NULL into a string).

// TestCandidateFamilyScan_Binding guards the row-scan wiring in client.go.
func TestCandidateFamilyScan_Binding(t *testing.T) {
	src := readProviderFile(t, "client.go")
	fnAt := strings.Index(src, "func (c *Client) loadCandidatesDB(")
	if fnAt < 0 {
		t.Fatal("loadCandidatesDB not found")
	}
	body := src[fnAt:]
	scanAt := strings.Index(body, "if err := rows.Scan(")
	if scanAt < 0 {
		t.Fatal("candidate row scan not found in loadCandidatesDB")
	}
	scanEnd := strings.Index(body[scanAt:], "); err != nil {")
	if scanEnd < 0 {
		t.Fatal("candidate row scan terminator not found")
	}
	scanList := body[scanAt : scanAt+scanEnd]

	if strings.Contains(scanList, "&cand.ModelFamily") {
		t.Fatal("candidate row scan must not bind &cand.ModelFamily directly — the column is NULL-able " +
			"(LEFT JOIN) and a plain string destination fails the whole candidate query on NULL")
	}
	if !strings.Contains(body[:scanAt], "var modelFamily *string") {
		t.Fatal("candidate row scan must declare `var modelFamily *string` (nil-able destination) before the scan")
	}
	familyAt := strings.Index(scanList, "&modelFamily,")
	canonicalAt := strings.Index(scanList, "&cand.CanonicalID,")
	if familyAt < 0 || canonicalAt < 0 || canonicalAt > familyAt {
		t.Fatal("candidate row scan must bind &modelFamily right after &cand.CanonicalID (column order = scan order)")
	}
	// The outer SELECT lists mo.canonical_id then mo._mc_family — same order.
	if !strings.Contains(src, "mo.canonical_id,\n\t\t\tmo._mc_family") {
		t.Fatal("outer candidate SELECT must list mo._mc_family immediately after mo.canonical_id")
	}

	// NULL ⇒ empty wantFamily, never an error: the assignment must be
	// nil-guarded (an unguarded deref would trade the scan error for a panic).
	after := body[scanAt:]
	assignAt := strings.Index(after, "cand.ModelFamily = *modelFamily")
	if assignAt < 0 {
		t.Fatal("candidate row loop must copy *modelFamily into cand.ModelFamily after the scan")
	}
	guardAt := strings.Index(after, "if modelFamily != nil {")
	if guardAt < 0 || guardAt > assignAt {
		t.Fatal("cand.ModelFamily = *modelFamily must be guarded by `if modelFamily != nil {`")
	}
}

// TestCandidateFamilyScan_NullIsEmptyNotNullAnError_NilableDestination pins the
// NULL half through pgxmock: the nil-able destination turns NULL into nil.
//
// The opposite half — "a plain string destination REJECTS NULL" — is
// deliberately NOT asserted here: pgxmock silently yields "" for that scan,
// which is exactly why no pgxmock-based test could ever have caught the A6
// defect. It is pinned on a real connection in TestCandidateFamilyScan_RealDB.
func TestCandidateFamilyScan_NullIsEmptyNotNullAnError_NilableDestination(t *testing.T) {
	pool, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock: %v", err)
	}
	defer pool.Close()

	// 211 glm-asr: canonical row present, family NULL.
	rows := pgxmock.NewRows([]string{"_mc_family"}).AddRow(nil)
	pool.ExpectQuery(regexp.QuoteMeta("SELECT family")).WillReturnRows(rows)
	r, err := pool.Query(context.Background(), "SELECT family")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !r.Next() {
		t.Fatal("row missing")
	}
	var modelFamily *string
	if err := r.Scan(&modelFamily); err != nil {
		t.Fatalf("scanning NULL _mc_family through *string must succeed: %v", err)
	}
	if modelFamily != nil {
		t.Fatalf("NULL _mc_family must scan as nil, got %q", *modelFamily)
	}
	r.Close()
}

// TestCandidateFamilyScan_RealDB proves both halves on a real pgx connection
// (a plain SELECT — it creates nothing). Gated on TEST_DATABASE_URL and only
// runs against an itgate_* database, the repo's convention for disposable
// real-db legs (see AGENTS.md).
func TestCandidateFamilyScan_RealDB(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set — the *string scan idiom needs a real pgx connection")
	}
	if !strings.Contains(dsn, "/itgate_") {
		t.Skip("refusing to connect outside a disposable itgate_* database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, `SELECT a, b FROM (VALUES (NULL::text, 'zhipu-glm'::text), ('anthropic-claude'::text, NULL::text)) AS t(a, b)
		ORDER BY a NULLS FIRST`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	type pair struct{ a, b string }
	var got []pair
	for rows.Next() {
		var family, blockReason *string
		if err := rows.Scan(&family, &blockReason); err != nil {
			t.Fatalf("scan NULL/non-NULL text through *string: %v", err)
		}
		p := pair{}
		if family != nil {
			p.a = *family
		}
		if blockReason != nil {
			p.b = *blockReason
		}
		got = append(got, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	want := []pair{{"", "zhipu-glm"}, {"anthropic-claude", ""}}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// The failure mode that shipped with A6, on a real connection: a plain
	// string destination rejects NULL (this is the routing_database_error).
	bad, err := pool.Query(ctx, `SELECT NULL::text`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !bad.Next() {
		t.Fatalf("rows: %v", bad.Err())
	}
	var plain string
	if err := bad.Scan(&plain); err == nil {
		bad.Close()
		t.Fatal("scanning NULL into a plain string must fail on real pgx — if that ever changes the A6 defect " +
			"is no longer reachable and TestCandidateFamilyScan_Binding can be simplified")
	}
	bad.Close()
}
