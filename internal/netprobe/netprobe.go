// Package netprobe answers one question for the executor: is the network up?
// A step that failed while it is down was interrupted, not failed, and is run
// again once it returns (NM-I1).
//
// A host is reachable when a TLS handshake with it completes and its
// certificate verifies for its name. A bare TCP connect is not enough: a
// captive portal (hotel or train wifi) accepts the connection and fails every
// real call. A "tcp:" prefix asks for a plain connect instead, for a proxy,
// which speaks no TLS itself.
package netprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/url"
	"strings"
	"time"
)

// tcpPrefix marks a host checked by a plain TCP connect.
const tcpPrefix = "tcp:"

// DefaultHosts are probed when the operator configured none: the agent
// providers and the forge a run talks to.
var DefaultHosts = []string{"api.anthropic.com:443", "api.openai.com:443", "github.com:443"}

// Hosts is what to probe. A configured list wins (an empty one disables the
// probe, so the network always reads as up); otherwise an HTTPS proxy from the
// environment, since behind one the hosts above are not dialled directly;
// otherwise DefaultHosts.
func Hosts(configured []string, getenv func(string) string) []string {
	if configured != nil {
		return configured
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if host := proxyHost(getenv(key)); host != "" {
			return []string{tcpPrefix + host}
		}
	}
	return DefaultHosts
}

func proxyHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// Reachable reports whether any host completes a verified TLS handshake (or,
// with the "tcp:" prefix, a TCP connect) within timeout. No hosts means
// probing is off, which reads as reachable.
func Reachable(ctx context.Context, hosts []string, timeout time.Duration) bool {
	return reachable(ctx, hosts, timeout, nil)
}

// reachable is Reachable with the roots certificates verify against (nil:
// the system's), so tests can trust their own server.
func reachable(ctx context.Context, hosts []string, timeout time.Duration, roots *x509.CertPool) bool {
	if len(hosts) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make(chan bool, len(hosts))
	for _, host := range hosts {
		go func(host string) {
			results <- dial(ctx, host, roots)
		}(host)
	}
	for range hosts {
		if <-results {
			return true
		}
	}
	return false
}

func dial(ctx context.Context, host string, roots *x509.CertPool) bool {
	var conn net.Conn
	var err error
	if plain, ok := strings.CutPrefix(host, tcpPrefix); ok {
		var d net.Dialer
		conn, err = d.DialContext(ctx, "tcp", plain)
	} else {
		name, _, splitErr := net.SplitHostPort(host)
		if splitErr != nil {
			return false
		}
		d := tls.Dialer{Config: &tls.Config{ServerName: name, RootCAs: roots, MinVersion: tls.VersionTLS12}}
		conn, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
