package netprobe

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A verified TLS handshake reads as up; a server whose certificate does not
// verify - a captive portal answering for the real host - reads as down; a
// "tcp:" host only needs to accept the connection.
func TestReachable(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "https://")
	roots := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	ctx := context.Background()

	// httptest's certificate covers 127.0.0.1, so it verifies against roots.
	if !reachable(ctx, []string{addr}, time.Second, roots) {
		t.Fatal("a verified TLS handshake must read as up")
	}
	if reachable(ctx, []string{addr}, time.Second, nil) {
		t.Fatal("a certificate that does not verify (a captive portal) must read as down")
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := closed.Addr().String()
	closed.Close()
	if reachable(ctx, []string{"tcp:" + down}, time.Second, nil) {
		t.Fatal("a closed port must read as down")
	}
	if !reachable(ctx, []string{"tcp:" + down, "tcp:" + addr}, time.Second, nil) {
		t.Fatal("one reachable host must read as up")
	}
	if !Reachable(ctx, nil, time.Second) {
		t.Fatal("no hosts (probing off) must read as up")
	}
}

func TestHosts(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	if got := Hosts(nil, getenv); !slices.Equal(got, DefaultHosts) {
		t.Fatalf("default = %v", got)
	}
	env["HTTPS_PROXY"] = "http://proxy.corp:3128"
	if got := Hosts(nil, getenv); !slices.Equal(got, []string{"tcp:proxy.corp:3128"}) {
		t.Fatalf("proxy = %v", got)
	}
	if got := Hosts([]string{}, getenv); len(got) != 0 {
		t.Fatalf("an explicit empty list must disable probing, got %v", got)
	}
}
