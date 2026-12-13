//go:build linux || darwin

package terminal

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testServer(t *testing.T) (*Handler, *httptest.Server) {
	t.Helper()
	h, err := New(Config{Workspace: t.TempDir(), Shell: "sh"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	return h, srv
}

func createSession(t *testing.T, srv *httptest.Server) Summary {
	t.Helper()
	r, err := srv.Client().Post(srv.URL+"/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("POST status %d: %s", r.StatusCode, b)
	}
	var entry Summary
	if err = json.NewDecoder(r.Body).Decode(&entry); err != nil || len(entry.ID) != 32 || entry.Clients != 0 || entry.Exited {
		t.Fatalf("POST result: %+v %v", entry, err)
	}
	return entry
}

func listSessions(t *testing.T, srv *httptest.Server) []Summary {
	t.Helper()
	r, err := srv.Client().Get(srv.URL + "/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var result struct{ Sessions []Summary }
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET status %d", r.StatusCode)
	}
	if err = json.NewDecoder(r.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result.Sessions
}

func dialSession(t *testing.T, srv *httptest.Server, id string) *websocket.Conn {
	t.Helper()
	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second, Subprotocols: []string{"webmcp-terminal"}}
	c, r, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/sessions/"+id+"/ws", http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatalf("WS upgrade: %v (%v)", err, r)
	}
	if c.Subprotocol() != "webmcp-terminal" {
		t.Fatalf("WS negotiated protocol %q", c.Subprotocol())
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func nextMatching(t *testing.T, c *websocket.Conn, typ int, want string) string {
	t.Helper()
	var got strings.Builder
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for got.Len() < 256<<10 {
		kind, msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %q: got %q: %v", want, got.String(), err)
		}
		if typ != kind {
			continue
		}
		got.Write(msg)
		if strings.Contains(got.String(), want) {
			return got.String()
		}
	}
	t.Fatalf("waiting for %q: reached output limit", want)
	return ""
}
func sendInput(t *testing.T, c *websocket.Conn, input string) {
	t.Helper()
	if err := c.WriteMessage(websocket.BinaryMessage, []byte(input)); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserTerminalRoundTripAndReconnect(t *testing.T) {
	h, srv := testServer(t)
	entry := createSession(t, srv)
	a := dialSession(t, srv, entry.ID)
	nextMatching(t, a, websocket.TextMessage, `"writable":true`)
	sendInput(t, a, "printf 'first-%s' 'output'; pwd\n")
	nextMatching(t, a, websocket.BinaryMessage, h.workspace)
	b := dialSession(t, srv, entry.ID)
	nextMatching(t, b, websocket.TextMessage, `"writable":false`)
	nextMatching(t, b, websocket.BinaryMessage, "first-output")
	sendInput(t, b, "printf 'read-only-%s' 'bad'\n")
	sendInput(t, a, "printf 'other-%s' 'ok'\n")
	if got := nextMatching(t, b, websocket.BinaryMessage, "other-ok"); strings.Contains(got, "read-only-bad") {
		t.Fatalf("observer input accepted: %q", got)
	}
	if entries := listSessions(t, srv); len(entries) != 1 || entries[0].Clients != 2 || !entries[0].ControllerAttached {
		t.Fatalf("wrong active listing: %+v", entries)
	}
	_ = a.Close()
	nextMatching(t, b, websocket.TextMessage, `"writable":true`)
	if err := b.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":92,"rows":42}`)); err != nil {
		t.Fatal(err)
	}
	sendInput(t, b, "stty size; printf 'promoted-%s' 'ok'\n")
	got := nextMatching(t, b, websocket.BinaryMessage, "promoted-ok")
	if !strings.Contains(got, "42 92") || strings.Contains(got, "read-only-bad") {
		t.Fatalf("incorrect output: %q", got)
	}
	sendInput(t, b, "exit\n")
	nextMatching(t, b, websocket.TextMessage, `"type":"exit"`)
	if entries := listSessions(t, srv); len(entries) != 1 || !entries[0].Exited || entries[0].ControllerAttached {
		t.Fatalf("wrong exit listing: %+v", entries)
	}
	d := dialSession(t, srv, entry.ID)
	nextMatching(t, d, websocket.TextMessage, `"writable":false`)
	nextMatching(t, d, websocket.BinaryMessage, "promoted-ok")
	q, _ := http.NewRequest(http.MethodDelete, srv.URL+"/sessions/"+entry.ID, nil)
	resp, err := srv.Client().Do(q)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || len(listSessions(t, srv)) != 0 {
		t.Fatalf("delete status %d", resp.StatusCode)
	}
}

func TestCloseWithLiveShellAndBrowser(t *testing.T) {
	h, srv := testServer(t)
	entry := createSession(t, srv)
	c := dialSession(t, srv, entry.ID)
	nextMatching(t, c, websocket.TextMessage, `"writable":true`)
	// A running foreground command and a blocked PTY reader must not
	// prevent shutdown or leave the browser connection reusable.
	sendInput(t, c, "sleep 30\n")
	done := make(chan error, 1)
	go func() { done <- h.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("terminal shutdown did not reap its workers")
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	limit := 10
	for ; limit > 0; limit-- {
		if _, _, err := c.ReadMessage(); err != nil {
			break
		}
	}
	if limit == 0 {
		t.Fatal("websocket still open after shutdown")
	}
	r, err := srv.Client().Post(srv.URL+"/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("creation after close: %d", r.StatusCode)
	}
}

func TestSessionLimit(t *testing.T) {
	_, srv := testServer(t)
	for range maxSessions {
		createSession(t, srv)
	}
	if n := len(listSessions(t, srv)); n != maxSessions {
		t.Fatalf("listed %d terminals", n)
	}
	r, err := srv.Client().Post(srv.URL+"/sessions", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatal(fmt.Sprintf("over limit HTTP %d", r.StatusCode))
	}
}

func TestSilentWriterReleasesControlWithoutKillingPTY(t *testing.T) {
	h, srv := testServer(t)
	entry := createSession(t, srv)
	h.mu.Lock()
	s := h.sessions[entry.ID]
	h.mu.Unlock()
	short := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveWS(w, r, nil, 500*time.Millisecond)
	}))
	defer short.Close()
	silent := dialSession(t, short, entry.ID)
	nextMatching(t, silent, websocket.TextMessage, `"writable":true`)
	// No further reads on this socket, so it cannot answer pings.
	other := dialSession(t, srv, entry.ID)
	nextMatching(t, other, websocket.TextMessage, `"writable":false`)
	nextMatching(t, other, websocket.TextMessage, `"writable":true`)
	sendInput(t, other, "pwd\n")
	nextMatching(t, other, websocket.BinaryMessage, h.workspace)
}
