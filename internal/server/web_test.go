package server

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stevessr/web-mcp/internal/settings"
)

func consolePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	if err = ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestConsoleDefaultOffAndNoMCPRouting(t *testing.T) {
	t.Setenv("WEB_MCP_CONSOLE", "0")
	t.Setenv("WEB_MCP_CONSOLE_VNC_TARGET", "127.0.0.1:1")
	s, err := startWithSettings(t.TempDir(), "127.0.0.1:0", settings.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if s.ConsoleURL != "" {
		t.Fatal("web console was enabled automatically")
	}
	out, err := http.Get(strings.TrimSuffix(s.URL, "/mcp") + "/console/")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Body.Close()
	if out.StatusCode != http.StatusNotFound {
		t.Fatalf("MCP listener serves console: %d", out.StatusCode)
	}
}

func TestConsoleOwnerGrantRealWebSocketAndStop(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	const banner = "RFB 003.008\n"
	backendInput := make(chan string, 1)
	backendClosed := make(chan error, 1)
	go func() {
		c, err := backend.Accept()
		if err != nil {
			backendClosed <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(7 * time.Second))
		if _, err = io.WriteString(c, banner); err != nil {
			backendClosed <- err
			return
		}
		raw := make([]byte, len(banner))
		if _, err = io.ReadFull(c, raw); err != nil {
			backendClosed <- err
			return
		}
		backendInput <- string(raw)
		_, err = c.Read(raw)
		backendClosed <- err
	}()
	t.Setenv("WEB_MCP_CONSOLE", "1")
	t.Setenv("WEB_MCP_CONSOLE_PORT", consolePort(t))
	t.Setenv("WEB_MCP_CONSOLE_ORIGIN", "")
	t.Setenv("WEB_MCP_CONSOLE_TERMINAL", "0")
	t.Setenv("WEB_MCP_CONSOLE_VNC_TARGET", backend.Addr().String())
	s, err := startWithSettings(t.TempDir(), "127.0.0.1:0", settings.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	origin := strings.TrimSuffix(s.ConsoleURL, "/console/")
	if origin == strings.TrimSuffix(s.URL, "/mcp") {
		t.Fatal("console shares the tunneled MCP listener")
	}
	const path = "/console/api/vnc/ws"
	grant, err := http.NewRequest(http.MethodPost, origin+"/console/api/grant", strings.NewReader(`{"path":"/console/api/vnc/ws"}`))
	if err != nil {
		t.Fatal(err)
	}
	grant.Header.Set("Origin", origin)
	grant.Header.Set("Authorization", "Bearer "+s.Token)
	client := &http.Client{Timeout: 4 * time.Second}
	out, err := client.Do(grant)
	if err != nil {
		t.Fatal(err)
	}
	var issued struct{ Ticket string }
	if out.StatusCode != 200 || json.NewDecoder(out.Body).Decode(&issued) != nil || issued.Ticket == "" {
		t.Fatalf("grant failed: %d", out.StatusCode)
	}
	_ = out.Body.Close()
	u, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	u.Scheme = "ws"
	u.Path = path
	dial := websocket.Dialer{HandshakeTimeout: 4 * time.Second, Subprotocols: []string{"binary", "webmcp-ticket." + issued.Ticket}}
	headers := http.Header{"Origin": []string{origin}}
	c, out, err := dial.Dial(u.String(), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Subprotocol() != "binary" || strings.Contains(out.Header.Get("Sec-WebSocket-Protocol"), issued.Ticket) {
		t.Fatal("ticket leaked in handshake")
	}
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	kind, b, err := c.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || string(b) != banner {
		t.Fatalf("bad RFB greeting: %d %q %v", kind, b, err)
	}
	if err := c.WriteMessage(websocket.BinaryMessage, []byte(banner)); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-backendInput:
		if input != banner {
			t.Fatal("backend did not receive RFB client version")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("RFB input timed out")
	}
	replay, denied, e := dial.Dial(u.String(), headers)
	if replay != nil {
		replay.Close()
	}
	if denied != nil {
		defer denied.Body.Close()
	}
	if e == nil || denied == nil || denied.StatusCode != 401 {
		t.Fatal("WebSocket accepted reused grant")
	}
	s.Stop()
	select {
	case e := <-backendClosed:
		if !errors.Is(e, io.EOF) {
			t.Fatalf("VNC backend not closed: %v", e)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("VNC backend still live after stop")
	}
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("browser WebSocket still live after stop")
	}
}

func TestConsoleTerminalReconnectUsesFreshGrant(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("web terminal PTY is supported on POSIX desktop hosts")
	}
	t.Setenv("WEB_MCP_CONSOLE", "1")
	t.Setenv("WEB_MCP_CONSOLE_PORT", consolePort(t))
	t.Setenv("WEB_MCP_CONSOLE_ORIGIN", "")
	t.Setenv("WEB_MCP_CONSOLE_TERMINAL", "1")
	t.Setenv("WEB_MCP_CONSOLE_VNC_TARGET", "")
	s, err := startWithSettings(t.TempDir(), "127.0.0.1:0", settings.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	origin := strings.TrimSuffix(s.ConsoleURL, "/console/")
	client := &http.Client{Timeout: 5 * time.Second}
	httpAction := func(method, p, body string, want int, target any) {
		t.Helper()
		r, err := http.NewRequest(method, origin+p, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+s.Token)
		r.Header.Set("Origin", origin)
		o, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Body.Close()
		if o.StatusCode != want {
			t.Fatalf("%s %s: HTTP %d (want %d)", method, p, o.StatusCode, want)
		}
		if target != nil && json.NewDecoder(o.Body).Decode(target) != nil {
			t.Fatal("invalid response JSON")
		}
	}
	const sessions = "/console/api/terminal/sessions"
	var opened struct{ ID string }
	httpAction("POST", sessions, "", 201, &opened)
	if opened.ID == "" {
		t.Fatal("session ID missing")
	}
	p := sessions + "/" + opened.ID + "/ws"
	connect := func() *websocket.Conn {
		t.Helper()
		var response struct{ Ticket string }
		httpAction("POST", "/console/api/grant", `{"path":"`+p+`"}`, 200, &response)
		d := websocket.Dialer{HandshakeTimeout: 5 * time.Second, Subprotocols: []string{"webmcp-terminal", "webmcp-ticket." + response.Ticket}}
		ws, result, err := d.Dial("ws"+strings.TrimPrefix(origin, "http")+p, http.Header{"Origin": []string{origin}})
		if err != nil {
			t.Fatal(err)
		}
		if ws.Subprotocol() != "webmcp-terminal" || strings.Contains(result.Header.Get("Sec-WebSocket-Protocol"), response.Ticket) {
			t.Fatal("wrong subprotocol or ticket leaked")
		}
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		return ws
	}
	waitOutput := func(ws *websocket.Conn, want string) {
		t.Helper()
		var b strings.Builder
		for b.Len() < 16<<10 {
			kind, v, err := ws.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.BinaryMessage {
				b.Write(v)
				if strings.Contains(b.String(), want) {
					return
				}
			}
		}
		t.Fatal("missing marker in terminal output")
	}
	first := connect()
	defer first.Close()
	if err := first.WriteMessage(websocket.BinaryMessage, []byte("printf 'web-mcp-%s\\n' retained\n")); err != nil {
		t.Fatal(err)
	}
	waitOutput(first, "web-mcp-retained")
	_ = first.Close()
	second := connect()
	defer second.Close()
	waitOutput(second, "web-mcp-retained")
	var state struct{ Sessions []struct{ ID string } }
	httpAction("GET", sessions, "", 200, &state)
	if len(state.Sessions) != 1 || state.Sessions[0].ID != opened.ID {
		t.Fatal("session was not retained")
	}
	httpAction("DELETE", sessions+"/"+opened.ID, "", 204, nil)
	httpAction("GET", sessions, "", 200, &state)
	if len(state.Sessions) != 0 {
		t.Fatal("closed terminal still present")
	}
}
