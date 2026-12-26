package db

import (
	"context"
	"testing"
	"time"
)

// During a blue/green release the active slot can still write to these tables.
// Replay must not block a live transaction for existing columns or indexes.
func TestHotBootReplayAlongsideLiveSlot(t *testing.T) {
	pool := scratchPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d := &DB{pool: pool}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE public.providers (id SERIAL PRIMARY KEY);
		CREATE TABLE public.schema_migrations (version TEXT PRIMARY KEY, description TEXT);
	`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		table  string
		ensure func(context.Context) error
	}{
		{"public.providers", d.ensureProxyManagementCanonicalSchema},
		{"public.request_journey_observation_outbox", d.ensureRequestJourneyObservationSchema},
	} {
		t.Run(tc.table, func(t *testing.T) {
			if err := tc.ensure(ctx); err != nil {
				t.Fatalf("first install: %v", err)
			}
			active, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer active.Rollback(ctx)
			if _, err := active.Exec(ctx, "LOCK TABLE "+tc.table+" IN ROW EXCLUSIVE MODE"); err != nil {
				t.Fatal(err)
			}
			replay, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			if err := tc.ensure(replay); err != nil {
				t.Fatalf("replay alongside live transaction: %v", err)
			}
		})
	}
}

// Never rely on the migration ledger alone. A stamped legacy installation
// may still have a nullable column, wrong default or an interrupted migration.
func TestHotBootRepairsDrift(t *testing.T) {
	pool := scratchPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d := &DB{pool: pool}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE public.providers (id SERIAL PRIMARY KEY, egress_profile TEXT DEFAULT 'legacy');
		INSERT INTO public.providers (egress_profile) VALUES (NULL), (''), ('proxy');
		CREATE TABLE public.schema_migrations (version TEXT PRIMARY KEY, description TEXT);
		INSERT INTO public.schema_migrations (version) VALUES ('646'), ('691');
	`); err != nil {
		t.Fatal(err)
	}
	if err := d.ensureProxyManagementCanonicalSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO public.providers DEFAULT VALUES;
		INSERT INTO public.providers (egress_profile) VALUES ('');
		ALTER TABLE public.providers DROP COLUMN proxy_subscription_id;
	`); err != nil {
		t.Fatal(err)
	}
	if err := d.ensureProxyManagementCanonicalSchema(ctx); err != nil {
		t.Fatal(err)
	}
	var correct bool
	if err := pool.QueryRow(ctx, `
		SELECT array_agg(egress_profile ORDER BY id)=ARRAY['direct','direct','proxy','direct','direct']
			AND count(proxy_subscription_id)=0
			AND (SELECT attnotnull FROM pg_attribute WHERE attrelid='public.providers'::regclass
				AND attname='egress_profile' AND NOT attisdropped)
		FROM public.providers`).Scan(&correct); err != nil || !correct {
		t.Fatalf("provider repair=%t error=%v", correct, err)
	}
	if err := d.ensureRequestJourneyObservationSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE public.request_journey_observation_outbox DROP COLUMN claim_fencing_token`); err != nil {
		t.Fatal(err)
	}
	if err := d.ensureRequestJourneyObservationSchema(ctx); err != nil {
		t.Fatalf("outbox repair: %v", err)
	}
	if _, err := pool.Exec(ctx, `SELECT claim_fencing_token FROM public.request_journey_observation_outbox LIMIT 0`); err != nil {
		t.Fatal(err)
	}
}
