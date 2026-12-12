package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stevessr/web-mcp/internal/runtime"
)

func TestHTTPWriteRequiresFreshApprovalAfterCancellation(t *testing.T) {
	dir := t.TempDir()
	s, err := start(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	client := &http.Client{}
	request := func(ctx context.Context) error {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":{"path":"notes.txt","content":"local note"}}}`
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+s.Token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK || !strings.Contains(string(data), "structuredContent") {
			return errors.New("unexpected MCP write response")
		}
		return nil
	}

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	waitFor := func(description string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", description, ctx.Err())
			case <-tick.C:
			}
		}
	}

	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- request(cancelled) }()
	var old runtime.Review
	waitFor("first pending approval", func() bool {
		var ok bool
		old, ok = s.Engine.Gate.PendingReview()
		return ok
	})
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
	waitFor("server recording cancellation", func() bool {
		for _, e := range s.Engine.Gate.History() {
			if e.ID != old.ID {
				continue
			}
			switch e.State {
			case "approved", "denied", "running":
				t.Fatalf("cancelled request got an invalid audit event: %s", e.State)
			case "approval expired or cancelled":
				return true
			}
		}
		return false
	})
	if s.Engine.Gate.Decide(old.ID, true) {
		t.Fatal("cancelled request remained approvable")
	}
	path := filepath.Join(dir, "notes.txt")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled request changed workspace: %v", err)
	}

	second := make(chan error, 1)
	go func() { second <- request(ctx) }()
	var newer runtime.Review
	waitFor("second pending approval", func() bool {
		var ok bool
		newer, ok = s.Engine.Gate.PendingReview()
		return ok
	})
	if newer.ID == old.ID || s.Engine.Gate.Decide(old.ID, true) {
		t.Fatal("prior approval ID applied to a new request")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write happened before the new request was approved: %v", err)
	}
	if !s.Engine.Gate.Decide(newer.ID, true) {
		t.Fatal("fresh approval was rejected")
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "local note" {
		t.Fatalf("approved write = %q, %v", data, err)
	}
}
