// Command model-costs reports supplier cost estimates from gateway logs.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/internal/routeeconomics"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("model-costs", flag.ContinueOnError)
	fromRaw := flags.String("from", "", "inclusive RFC3339 start, defaults to three hours before -to")
	toRaw := flags.String("to", "", "exclusive RFC3339 end, defaults to now")
	id := flags.String("request-id", "", "show costs for one request in the selected period")
	planCredential := flags.Int("plan-usage", 0, "summarize measured period usage for a subscription credential")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	to, err := parseTime(*toRaw, time.Now())
	if err != nil {
		return fmt.Errorf("invalid -to: %w", err)
	}
	from, err := parseTime(*fromRaw, to.Add(-routeeconomics.DefaultWindow))
	if err != nil {
		return fmt.Errorf("invalid -from: %w", err)
	}
	if !from.Before(to) {
		return fmt.Errorf("-from must be before -to")
	}
	if *planCredential < 0 || (*planCredential > 0 && (*id != "" || *fromRaw == "" || *toRaw == "")) {
		return fmt.Errorf("-plan-usage requires a positive credential ID, -from and -to")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("invalid DATABASE_URL")
	}
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return err
	}
	defer pool.Close()
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if *planCredential > 0 {
		usage, err := routeeconomics.LoadPlanUsage(ctx, pool, from, to, *planCredential)
		if err != nil {
			return err
		}
		return encoder.Encode(struct {
			From time.Time `json:"from"`
			To   time.Time `json:"to"`
			routeeconomics.PlanUsage
		}{from.UTC(), to.UTC(), usage})
	}
	if *id != "" {
		cost, err := routeeconomics.LoadRequest(ctx, pool, from, to, *id)
		if err != nil {
			return err
		}
		return encoder.Encode(cost)
	}

	stats, err := routeeconomics.LoadStats(ctx, pool, from, to, true)
	if err != nil {
		return err
	}
	return encoder.Encode(struct {
		From  time.Time              `json:"from"`
		To    time.Time              `json:"to"`
		Stats []routeeconomics.Stats `json:"stats"`
	}{from.UTC(), to.UTC(), stats})
}

func parseTime(raw string, fallback time.Time) (time.Time, error) {
	if raw == "" {
		return fallback, nil
	}
	return time.Parse(time.RFC3339, raw)
}
