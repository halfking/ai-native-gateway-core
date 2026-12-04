// mDNS LAN advertiser setup extracted from main() as Phase 5
// micro-extraction Round 5.
//
// The advertiser is optional: it only starts when cfg.LANAdvertise is set. The
// returned advertiser is consumed by the shutdown sequence in main(), so the
// caller keeps ownership of the Stop call.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"

	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/discovery"
)

// setupLANAdvertiser builds and starts the mDNS LAN advertiser.
//
// Parameters:
//   - cfg: gateway config; cfg.LANAdvertise gates the whole block, cfg.Listen
//     supplies the advertised port
//   - ctx: signal-cancellable context for shutdown coordination
//
// Returns:
//   - *discovery.LANAdvertiser: running advertiser, or nil when disabled or
//     when Start failed
//
// Design notes:
//   - Port parsing falls back to 8781 when cfg.Listen carries no usable port.
//   - The port is suffixed into the instance name on purpose: blue-green keeps
//     TWO gateway processes (:8781/:8782) on one host, and hashicorp/mdns does
//     no conflict probing — identical instance names would give one name two
//     SRV records pointing at different ports.
//   - Start failure is logged and downgraded to nil rather than fatal: mDNS
//     advertisement is an optional convenience, not a serving dependency.
func setupLANAdvertiser(cfg *config.Config, ctx context.Context) *discovery.LANAdvertiser {
	var lanAdvertiser *discovery.LANAdvertiser
	if cfg.LANAdvertise {
		// Parse port from cfg.Listen (e.g., ":8781" or "0.0.0.0:8781")
		listenPort := 8781 // default
		_, portStr, err := net.SplitHostPort(cfg.Listen)
		if err == nil {
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				listenPort = p
			}
		}

		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "llm-gateway"
		}
		// Suffix the port into the instance name: blue-green keeps TWO
		// gateway processes (:8781/:8782) on one host, and hashicorp/mdns
		// does no conflict probing — identical instance names would give
		// one name two SRV records pointing at different ports.
		instanceName := fmt.Sprintf("%s-%d", hostname, listenPort)

		apis := []string{"openai", "anthropic", "gemini"}
		lanAdvertiser = discovery.NewLANAdvertiser(
			instanceName,
			listenPort,
			Version(),
			apis,
		)

		// Use signal-cancellable context for proper shutdown coordination
		if err := lanAdvertiser.Start(ctx); err != nil {
			slog.Error("failed to start mDNS advertiser", "error", err)
			lanAdvertiser = nil
		}
	}
	return lanAdvertiser
}
