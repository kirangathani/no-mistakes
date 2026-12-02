// Package netprobe answers one question for the executor: is the network up?
// A step that failed while it is down was interrupted, not failed, and is run
// again once it returns (NM-I1).
package netprobe

import (
	"context"
	"net"
	"net/url"
	"strings"
	"time"
)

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
			return []string{host}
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

// Reachable reports whether any host accepts a TCP connection within timeout.
// No hosts means probing is off, which reads as reachable.
func Reachable(ctx context.Context, hosts []string, timeout time.Duration) bool {
	if len(hosts) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make(chan bool, len(hosts))
	for _, host := range hosts {
		go func(host string) {
			var d net.Dialer
			conn, err := d.DialContext(ctx, "tcp", host)
			if err == nil {
				conn.Close()
			}
			results <- err == nil
		}(host)
	}
	for range hosts {
		if <-results {
			return true
		}
	}
	return false
}
