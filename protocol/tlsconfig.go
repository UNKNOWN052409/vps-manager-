// Package protocol provides shared types, marshaling, and configuration helpers
// for all OmegaVPS modules.
package protocol

import (
	"crypto/tls"
	"os"
)

// TLSConfig returns a *tls.Config appropriate for the environment.
// When FABRIC_TLS_VERIFY=1 or OMEGAVPS_TLS_VERIFY=1, it performs full
// certificate verification (production). Otherwise, it skips verification
// (development default for backward compatibility).
func TLSConfig(serverName string) *tls.Config {
	verify := os.Getenv("FABRIC_TLS_VERIFY")
	if verify == "" {
		verify = os.Getenv("OMEGAVPS_TLS_VERIFY")
	}

	cfg := &tls.Config{
		InsecureSkipVerify: verify != "1",
	}
	if serverName != "" {
		cfg.ServerName = serverName
	}
	return cfg
}

// TLSInsecure returns true if TLS verification is disabled.
func TLSInsecure() bool {
	verify := os.Getenv("FABRIC_TLS_VERIFY")
	if verify == "" {
		verify = os.Getenv("OMEGAVPS_TLS_VERIFY")
	}
	return verify != "1"
}
