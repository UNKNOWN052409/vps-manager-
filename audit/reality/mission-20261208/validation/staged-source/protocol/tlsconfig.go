// Package protocol provides shared types, marshaling, and configuration helpers
// for all OmegaVPS modules.
package protocol

import (
	"crypto/tls"
	"os"
)

// TLSConfig returns a *tls.Config appropriate for the environment.
// By default, it performs full certificate verification (secure).
// Set FABRIC_TLS_INSECURE=1 or OMEGAVPS_TLS_INSECURE=1 to skip
// verification (development only).
func TLSConfig(serverName string) *tls.Config {
	insecure := os.Getenv("FABRIC_TLS_INSECURE")
	if insecure == "" {
		insecure = os.Getenv("OMEGAVPS_TLS_INSECURE")
	}

	cfg := &tls.Config{
		InsecureSkipVerify: insecure == "1",
	}
	if serverName != "" {
		cfg.ServerName = serverName
	}
	return cfg
}

// TLSInsecure returns true if TLS verification is disabled.
func TLSInsecure() bool {
	insecure := os.Getenv("FABRIC_TLS_INSECURE")
	if insecure == "" {
		insecure = os.Getenv("OMEGAVPS_TLS_INSECURE")
	}
	return insecure == "1"
}
