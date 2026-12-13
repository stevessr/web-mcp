package webconsole

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	addr      = "127.0.0.1:8766"
	local     = "http://" + addr
	public    = "https://desktop.example.test"
	testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func setup(t *testing.T, next http.Handler) *console {
	t.Helper()
	h, err := New(Config{Token: testToken, ListenAddr: addr, PublicOrigin: public, Terminal: next, VNC: next})
	if err != nil {
		t.Fatal(err)
	}
	return h.(*console)
}

func call(method, path, origin, token, body string) *http.Request {
	r := httptest.NewRequest(method, local+path, strings.NewReader(body))
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func status(h http.Handler, r *http.Request) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func receiveGrant(t *testing.T, h http.Handler, path, origin string) string {
	t.Helper()
	r := call("POST", api+"/grant", origin, testToken, fmt.Sprintf("{\"path\":%q}", path))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var response struct {
		Ticket    string
		ExpiresIn int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Ticket) != 43 || response.ExpiresIn != 30 {
		t.Fatalf("wrong grant response: %d", w.Code)
	}
	return response.Ticket
}

func handshake(path, origin, protocol, ticket string) *http.Request {
	r := call("GET", path, origin, "", "")
	r.Header.Set("Connection", "keep-alive, Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Protocol", protocol+", "+ticketPrefix+ticket)
	return r
}

func TestOneUseConcurrentGrantIsAtomic(t *testing.T) {
	var passes atomic.Int32
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-WebSocket-Protocol") != "binary" || r.Header.Get("Authorization") != "" {
			t.Error("credential leaked to downstream")
		}
		passes.Add(1)
		w.WriteHeader(http.StatusSwitchingProtocols)
	}))
	ticket := receiveGrant(t, c, vncEndpoint, local)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := status(c, handshake(vncEndpoint, local, "binary", ticket))
			if n != 101 && n != 401 {
				t.Errorf("unexpected response %d", n)
			}
		}()
	}
	wg.Wait()
	if got := passes.Load(); got != 1 {
		t.Fatalf("redeemed %d times", got)
	}
}

func TestGrantBoundToOriginAndSession(t *testing.T) {
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/alpha/ws" || r.Header.Get("Sec-WebSocket-Protocol") != "webmcp-terminal" {
			t.Errorf("wrong downstream routing or protocol: %s", r.URL.Path)
		}
		w.WriteHeader(101)
	}))
	path := terminalPrefix + "/sessions/alpha/ws"
	ticket := receiveGrant(t, c, path, public)
	for _, r := range []*http.Request{
		handshake(vncEndpoint, public, "binary", ticket),
		handshake(terminalPrefix+"/sessions/bravo/ws", public, "webmcp-terminal", ticket),
		handshake(path, local, "webmcp-terminal", ticket),
	} {
		if n := status(c, r); n != 401 {
			t.Errorf("invalid scope admitted: %d", n)
		}
	}
	if n := status(c, handshake(path, public, "webmcp-terminal", ticket)); n != 101 {
		t.Fatalf("correct scope was not admitted: %d", n)
	}
	if n := status(c, handshake(path, public, "webmcp-terminal", ticket)); n != 401 {
		t.Fatalf("replay admitted: %d", n)
	}
}

func TestMalformedUpgradeAndExpiration(t *testing.T) {
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(101) }))
	when := time.Unix(1, 0)
	c.now = func() time.Time { return when }
	ticket := receiveGrant(t, c, vncEndpoint, local)
	r := handshake(vncEndpoint, local, "binary", ticket)
	r.Header.Set("Sec-WebSocket-Key", "bad")
	if n := status(c, r); n != 400 {
		t.Fatalf("malformed upgrade: %d", n)
	}
	r = handshake(vncEndpoint, local, "binary", ticket)
	r.Header.Add("Sec-WebSocket-Protocol", ticketPrefix+ticket)
	if n := status(c, r); n != 401 {
		t.Fatalf("duplicate grant: %d", n)
	}
	if n := status(c, handshake(vncEndpoint, local, "binary", ticket)); n != 101 {
		t.Fatalf("invalid upgrades consumed grant: %d", n)
	}
	expiring := receiveGrant(t, c, vncEndpoint, local)
	when = when.Add(30 * time.Second)
	if n := status(c, handshake(vncEndpoint, local, "binary", expiring)); n != 401 {
		t.Fatalf("expired grant admitted: %d", n)
	}
	if len(c.tickets) != 0 {
		t.Fatal("expired grants were not purged")
	}
}

func TestPasswordAndOriginRequiredAndMCPNotExposed(t *testing.T) {
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("shared access token reached admin subservice")
		}
		w.WriteHeader(204)
	}))
	grantPath := api + "/grant"
	body := "{\"path\":\"" + vncEndpoint + "\"}"
	tests := []struct {
		r *http.Request
		n int
	}{
		{call("POST", grantPath, local, "wrong", body), 401},
		{call("POST", grantPath, "https://desktop.example.evil", testToken, body), 403},
		{call("POST", grantPath, "", testToken, body), 403},
		{call("POST", grantPath, local, testToken, "{\"path\":\"/mcp\"}"), 400},
		{call("POST", grantPath, local, testToken, body+" {}"), 400},
		{call("POST", "/mcp", local, testToken, body), 404},
		{call("GET", vncEndpoint+"?ticket=wrong", local, testToken, ""), 404},
		{call("DELETE", terminalPrefix+"/sessions/foo", "", testToken, ""), 403},
		{call("DELETE", terminalPrefix+"/sessions/foo", local, testToken, ""), 204},
		{call("GET", terminalPrefix+"/sessions", "", testToken, ""), 204},
	}
	for _, tt := range tests {
		if n := status(c, tt.r); n != tt.n {
			t.Errorf("%s %s returned %d, want %d", tt.r.Method, tt.r.URL.Path, n, tt.n)
		}
	}
	r := call("GET", "/console/", local, "", "")
	r.Host = "attacker.example"
	if n := status(c, r); n != 403 {
		t.Fatalf("unrecognized Host admitted: %d", n)
	}
}

func TestAssetsAndTicketCap(t *testing.T) {
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(101) }))
	w := httptest.NewRecorder()
	c.ServeHTTP(w, call("GET", "/console/", "", "", ""))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("asset protection missing")
	}
	for i := 0; i < maxTickets; i++ {
		receiveGrant(t, c, vncEndpoint, local)
	}
	if n := status(c, call("POST", api+"/grant", local, testToken, fmt.Sprintf("{\"path\":%q}", vncEndpoint))); n != 429 {
		t.Fatalf("ticket limit did not apply: %d", n)
	}
}

func TestConfigCannotBindOrAuthorizeArbitraryOrigins(t *testing.T) {
	for _, cfg := range []Config{
		{Token: testToken, ListenAddr: "0.0.0.0:8766"},
		{Token: testToken, ListenAddr: "localhost:8766"},
		{Token: "weak", ListenAddr: addr},
		{Token: testToken, ListenAddr: addr, PublicOrigin: "http://example.test"},
		{Token: testToken, ListenAddr: addr, PublicOrigin: "https://example.test/path"},
		{Token: testToken, ListenAddr: addr, PublicOrigin: "https://name:password@example.test"},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestGrantRequiresSameHostAndUnambiguousHandshake(t *testing.T) {
	c := setup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(101) }))
	ticket := receiveGrant(t, c, vncEndpoint, public)
	request := func() *http.Request { return handshake(vncEndpoint, public, "binary", ticket) }
	r := request()
	r.Host = "desktop.example.test"
	if n := status(c, r); n != 401 {
		t.Fatalf("grant changed host: %d", n)
	}
	for _, h := range []string{"Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version"} {
		r := request()
		r.Header.Add(h, r.Header.Get(h))
		if n := status(c, r); n != 400 {
			t.Errorf("duplicate %s: %d", h, n)
		}
	}
	if n := status(c, request()); n != 101 {
		t.Fatalf("valid upgrade failed: %d", n)
	}
}
