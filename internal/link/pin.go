package link

import (
	"crypto/tls"

	"github.com/dalton-hq/semper/internal/devices"
)

// pinnedConfig is TLS 1.3 with the device's certificate, refusing any
// server whose key hash is not daemonID (DECISIONS 222). The
// computer's certificate is self-signed, so no chain can check it: the
// chain check is off and the pin replaces it, on every connection. This is
// the one file Semper ships that may turn the chain check off; the
// endpoint package's security test names it and checks the pin is here.
func pinnedConfig(cert tls.Certificate, daemonID string, protos []string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, // replaced by the pin below
		NextProtos:         protos,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return ErrWrongComputer
			}
			h, err := devices.KeyHash(cs.PeerCertificates[0].PublicKey)
			if err != nil || h != daemonID {
				return ErrWrongComputer
			}
			return nil
		},
	}
}
