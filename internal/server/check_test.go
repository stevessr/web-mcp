package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckConnectionDiscoversToolsWithoutApproval(t *testing.T) {
	s, err := start(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bad := &Server{URL: s.URL, Token: "incorrect"}
	if _, err := bad.CheckConnection(ctx); !errors.Is(err, ErrCheckHandshake) {
		t.Fatalf("wrong token: %v", err)
	}
	if n, err := s.CheckConnection(ctx); n != 5 || err != nil {
		t.Fatalf("actual MCP discovery: %d, %v", n, err)
	}
	if h := s.Engine.Gate.History(); len(h) != 0 {
		t.Fatalf("diagnostic must not invoke tools: %+v", h)
	}
}

func TestCheckConnectionStaysOnLoopbackAndRefusesRedirect(t *testing.T) {
	var redirected atomic.Bool
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected.Store(true)
	}))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	check := &Server{URL: src.URL + "/mcp", Token: "local-test-token"}
	if _, err := check.CheckConnection(ctx); !errors.Is(err, ErrCheckHandshake) || redirected.Load() {
		t.Fatalf("unexpected redirect result: %v, followed=%v", err, redirected.Load())
	}
	check.URL = "https://example.invalid/mcp"
	if _, err := check.CheckConnection(ctx); !errors.Is(err, ErrCheckEndpoint) {
		t.Fatalf("non-loopback endpoint not rejected: %v", err)
	}
}

func TestConnectionCheckRejectsTokenFromStoppedService(t *testing.T) {
	dir := t.TempDir()
	first, err := start(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	token := first.Token
	first.Stop()

	second, err := start(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	old := &Server{URL: second.URL, Token: token}
	if _, err := old.CheckConnection(ctx); !errors.Is(err, ErrCheckHandshake) {
		t.Fatalf("old token accepted or unexpected failure: %v", err)
	}
	if n, err := second.CheckConnection(ctx); n != 5 || err != nil {
		t.Fatalf("fresh token did not work: %d, %v", n, err)
	}
}
