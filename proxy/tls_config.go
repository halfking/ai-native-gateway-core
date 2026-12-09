package proxy

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// configureTLSForUpstream creates a TLS configuration for upstream provider connections.
// P0 Fix: Addresses invalid_cert_chain issue by:
// 1. Setting ServerName (SNI) for certificate validation
// 2. Loading system root certificates
// 3. Adding detailed certificate verification logging
func configureTLSForUpstream(upstreamURL string) *tls.Config {
	tlsConfig := &tls.Config{
		// ServerName (SNI) must match the certificate CN or SAN
		ServerName: extractHostnameFromURL(upstreamURL),
		
		// MinVersion and MaxVersion for security
		MinVersion: tls.VersionTLS12,
		MaxVersion: tls.VersionTLS13,
		
		// In production, verify certificates. Set to true only for testing.
		InsecureSkipVerify: shouldInsecureSkipVerify(),
	}
	
	// Load system root certificates for verification
	rootCAs, err := x509.SystemCertPool()
	if err != nil {
		slog.Warn("failed to load system root certificates, using default verification",
			"error", err)
		// nil rootCAs means Go will use system defaults
	} else {
		tlsConfig.RootCAs = rootCAs
	}
	
	// Add certificate verification hook for detailed logging
	tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
		slog.Debug("TLS peer certificate verification",
			"cert_count", len(rawCerts),
			"verified_chain_count", len(verifiedChains))
		
		for i, certBytes := range rawCerts {
			cert, err := x509.ParseCertificate(certBytes)
			if err != nil {
				slog.Error("failed to parse certificate",
					"index", i,
					"error", err)
				continue
			}
			
			slog.Debug("certificate details",
				"subject", cert.Subject.String(),
				"issuer", cert.Issuer.String(),
				"not_before", cert.NotBefore.Format(time.RFC3339),
				"not_after", cert.NotAfter.Format(time.RFC3339),
				"dns_names", cert.DNSNames)
		}
		
		// Returning nil means the verification passed (or we're accepting it anyway)
		return nil
	}
	
	return tlsConfig
}

// extractHostnameFromURL extracts hostname from URL for SNI.
func extractHostnameFromURL(urlStr string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		slog.Warn("failed to parse upstream URL for SNI extraction",
			"url", urlStr,
			"error", err)
		return ""
	}
	
	host := u.Host
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		// Remove port if present
		host = host[:idx]
	}
	
	return host
}

// shouldInsecureSkipVerify returns whether to skip certificate verification.
// This should be false in production. Only enable for testing/development.
func shouldInsecureSkipVerify() bool {
	// Check environment variable for override (testing only)
	skipVerify := os.Getenv("TLS_INSECURE_SKIP_VERIFY")
	if skipVerify != "" && skipVerify != "false" && skipVerify != "0" {
		slog.Warn("TLS certificate verification disabled (testing only)",
			"env_var", "TLS_INSECURE_SKIP_VERIFY")
		return true
	}
	return false
}

// newHTTPClientWithTLS creates an HTTP client with proper TLS configuration.
// P0 Fix: Uses configureTLSForUpstream to properly handle certificate chains.
func newHTTPClientWithTLS(upstreamURL string, timeout time.Duration) *http.Client {
	tlsConfig := configureTLSForUpstream(upstreamURL)
	
	transport := &http.Transport{
		TLSClientConfig: tlsConfig,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:   100,
		MaxIdleConnsPerHost:   10,
		DisableCompression:    false,
		DisableKeepAlives:     false,
		ExpectContinueTimeout: 1 * time.Second,
	}
	
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}
}
