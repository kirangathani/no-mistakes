package netprobe

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"
)

func TestReachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	up := ln.Addr().String()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := ln2.Addr().String()
	ln2.Close()
	defer ln.Close()
	ctx := context.Background()
	if !Reachable(ctx, []string{down, up}, time.Second) {
		t.Fatal("one reachable host must read as up")
	}
	if Reachable(ctx, []string{down}, time.Second) {
		t.Fatal("no reachable host must read as down")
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
	if got := Hosts(nil, getenv); !slices.Equal(got, []string{"proxy.corp:3128"}) {
		t.Fatalf("proxy = %v", got)
	}
	if got := Hosts([]string{}, getenv); len(got) != 0 {
		t.Fatalf("an explicit empty list must disable probing, got %v", got)
	}
}
