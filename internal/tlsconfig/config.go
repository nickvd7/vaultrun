// Package tlsconfig is the TLS policy of the VaultRun API and the MCP HTTP
// server: TLS 1.3, preferring the hybrid post-quantum group X25519MLKEM768.
package tlsconfig

import "crypto/tls"

// Server returns the TLS configuration listeners use. TLS 1.2 is refused.
// The first curve is the hybrid key exchange; a client that offers it gets it.
func Server() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{
			tls.X25519MLKEM768,
			tls.X25519,
			tls.CurveP256,
		},
	}
}
