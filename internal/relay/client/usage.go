package client

import (
	"net/url"
	"strconv"

	"golang.org/x/crypto/acme/autocert"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/usage"
)

// UsageTool is the relay's id in Settings, Usage (DECISIONS 183): every
// call the tunnel and the certificate make counts under it.
const UsageTool = "relay"

// The calls, as Settings, Usage names them.
const (
	ListenCall = "GET https://connect.<domain>/v1/listen"
	AcceptCall = "POST https://connect.<domain>/v1/accept/<one-use token>"
	ACMECall   = "ACME at acme-v02.api.letsencrypt.org"
)

// ACMEHost is Let's Encrypt's, from autocert's own directory address.
func ACMEHost() string {
	u, err := url.Parse(autocert.DefaultACMEDirectory)
	if err != nil {
		return ""
	}
	return u.Host
}

// Usage is what the relay's tunnel and the address's certificate do, for
// Settings, Usage. domain is the relay's; version is this Semper's, as its
// User-Agent says it.
func Usage(domain, version string) usage.Tool {
	connect := relay.ConnectHost(domain)
	addr := "https://<id>." + domain
	return usage.Tool{
		ID:      UsageTool,
		Name:    "Semper relay",
		Section: usage.Semper,
		Connects: "While the Semper connector is on with the Semper relay as its door, Semper keeps one connection open to " + connect +
			", and the relay forwards each platform's connection to this computer. TLS ends on this computer: the relay passes the encrypted bytes on and does not read them, " +
			"and it holds no key. Whoever runs the relay could get a certificate for this address and read the traffic; with your own Tailscale Funnel or your own address, the relay is not in the path. " +
			"Let's Encrypt issues this address's certificate and checks the name through the relay. " +
			"Off while the connector is off, or when you use your own Tailscale Funnel instead.",
		Hosts: []usage.Host{
			{Host: connect + ":443", What: "One signed request that keeps this computer's address open, then one connection for each platform's call, " +
				"carrying its encrypted bytes. No cookie, never a redirect."},
			{Host: ACMEHost() + ":443", What: "The ACME account and the order for this address's certificate: the name and a public key, never your words. " +
				"Never a redirect."},
		},
		SignIn: "No account. Semper makes a key pair once and keeps its private half in the OS keychain. The relay knows only the public half, " +
			"and your address, " + addr + ", comes from it. Each request is signed with the time and a one-use number.",
		Reads: []usage.Call{
			{Key: ListenCall, What: "Keeps this computer's address open. The relay names each new platform connection on it, with a one-use token and nothing of its content.",
				When: "While the connector is on with the relay. After a drop, again in " + usage.Duration(defaultMinBackoff) + ", then longer each time, up to " +
					usage.Duration(defaultMaxBackoff) + "."},
		},
		Writes: []usage.Call{
			{Key: AcceptCall, What: "Takes one platform connection over from the relay, then carries its encrypted bytes both ways.",
				When: "Each time a platform connects."},
			{Key: ACMECall, What: "Asks Let's Encrypt for this address's certificate, which it checks through the relay with TLS-ALPN-01.",
				When: "Once when the address is new, then before the certificate runs out. After a failure, again in " + usage.Duration(DefaultCertRetry) +
					", then longer each time, up to " + usage.Duration(MaxCertRetry) + "."},
		},
		WritesNote: "None of these carries your words in the clear: the platforms' calls cross the relay encrypted.",
		Never: []usage.Never{
			{Key: "Your words, tools or tokens to the relay in the clear", Why: "TLS ends on this computer. The relay passes the encrypted bytes on and does not read them."},
			{Key: "A key or a certificate to the relay", Why: "They stay in this computer's keychain."},
			{Key: "A redirect", Why: "Semper follows none, to or from the relay or Let's Encrypt."},
		},
		Identity: []usage.Header{
			{Host: connect, Name: relay.HeaderKey, Value: "<this Semper's public key>"},
			{Host: connect, Name: relay.HeaderTime, Value: "<seconds>"},
			{Host: connect, Name: relay.HeaderNonce, Value: "<a one-use number>"},
			{Host: connect, Name: relay.HeaderSignature, Value: "<an Ed25519 signature with the key in the keychain>"},
			{Host: connect, Name: "User-Agent", Value: ident.UserAgent(version)},
			{Host: ACMEHost(), Name: "User-Agent", Value: ident.UserAgent(version) + " golang.org/x/crypto/acme"},
		},
		IdentityNote: "The relay checks the signature, so only this Semper can open its address.",
		Inbound: []usage.Inbound{
			{Address: addr + "/mcp/*", Who: "Agents' platforms, through the Semper relay: the same door and the same sign-in as with Funnel.",
				Key: "Each call needs an access token Semper issued. Each public address has its own limit of calls a minute."},
			{Address: addr + " (TLS-ALPN-01)", Who: "Let's Encrypt, checking this address before it issues the certificate.",
				Key: "It reaches only the certificate check, for this one name."},
		},
		Keychain: []usage.Secret{
			{Service: config.KeychainService, Item: config.RelayKeyItem, What: "This Semper's relay key. It signs each request to the relay."},
			{Service: config.KeychainService, Item: config.RelayCertPrefix + "<name>#<n>",
				What: "This address's certificate and its key, and the Let's Encrypt account key, in pieces of " + strconv.Itoa(pieceSize) + " characters."},
		},
		Note: "Settings, Connections, a platform, Use your own Tailscale Funnel turns the relay off. Nothing works while this computer sleeps.",
	}
}
