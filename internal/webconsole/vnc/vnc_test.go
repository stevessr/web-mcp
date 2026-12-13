package vnc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTargetLoopbackOnly(t *testing.T) {
	for _, target := range []string{"", "localhost:5900", "8.8.8.8:5900", "[::]:5900", "127.0.0.1:0", "[fe80::1%eth0]:5900", "/tmp/service.sock"} {
		if _, err := New(Config{Target: target, Context: t.Context()}); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
	for _, target := range []string{"127.0.0.1:5900", "[::1]:5901", "[::ffff:127.0.0.1]:5902"} {
		if _, err := New(Config{Target: target, Context: t.Context()}); err != nil {
			t.Errorf("rejected %q: %v", target, err)
		}
	}
	if _, err := New(Config{Target: "127.0.0.1:5900"}); err == nil {
		t.Fatal("accepted a relay without service lifetime")
	}
}

func TestOfflineAssets(t *testing.T) {
	for _, prefix := range []string{"/console/assets/vnc", "/console/assets/vnc/"} {
		h := http.StripPrefix(prefix, Assets())
		for _, tc := range []struct {
			path string
			code int
		}{{"rfb.js", 200}, {"", 404}, {"not-present", 404}, {"NOTICE.md", 200}} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/assets/vnc/"+tc.path, nil))
			if rec.Code != tc.code {
				t.Fatalf("%q %q: HTTP %d, want %d", prefix, tc.path, rec.Code, tc.code)
			}
			if tc.path == "rfb.js" && (!strings.Contains(rec.Header().Get("Content-Type"), "javascript") || !bytes.Contains(rec.Body.Bytes(), []byte("credentialsrequired"))) {
				t.Fatal("not the JavaScript RFB bundle")
			}
		}
	}
}

func testRelay(t *testing.T) (*httptest.Server, *net.TCPListener, context.CancelFunc) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	h, err := New(Config{Target: l.Addr().String(), Context: ctx})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	t.Cleanup(cancel)
	return ts, l, cancel
}

func dial(t *testing.T, ts *httptest.Server, origin string, expect int) *websocket.Conn {
	t.Helper()
	d := websocket.Dialer{HandshakeTimeout: time.Second, Subprotocols: []string{"binary"}}
	head := http.Header{}
	if origin != "" {
		head.Set("Origin", origin)
	}
	ws, res, err := d.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), head)
	if expect == http.StatusSwitchingProtocols {
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	if ws != nil {
		_ = ws.Close()
	}
	if res != nil {
		_ = res.Body.Close()
	}
	if err == nil || res == nil || res.StatusCode != expect {
		t.Fatalf("HTTP wanted %d, got %v, %v", expect, res, err)
	}
	return nil
}

func TestOriginRejectedBeforeBackendDial(t *testing.T) {
	ts, backend, _ := testRelay(t)
	dial(t, ts, "", http.StatusForbidden)
	dial(t, ts, "https://other.invalid", http.StatusForbidden)
	dial(t, ts, ts.URL+"/", http.StatusForbidden)
	_ = backend.SetDeadline(time.Now().Add(30 * time.Millisecond))
	if c, err := backend.Accept(); err == nil {
		_ = c.Close()
		t.Fatal("rejected origin dialed backend")
	}
}

func TestRejectNonRFBBackendBeforeUpgrade(t *testing.T) {
	for _, banner := range []string{"HTTP/1.1 200", "RFB 003.X08\n", "RFB 003.008\r", "RFB 003_008\n"} {
		t.Run(banner, func(t *testing.T) {
			ts, backend, _ := testRelay(t)
			done := make(chan error, 1)
			go func() {
				c, err := backend.Accept()
				if err != nil {
					done <- err
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err = io.WriteString(c, banner); err != nil {
					done <- err
					return
				}
				if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
					done <- fmt.Errorf("non-RFB backend received %d bytes or was not closed: %v", n, err)
					return
				}
				done <- nil
			}()
			dial(t, ts, ts.URL, http.StatusBadGateway)
			awaitRFB(t, done)
		})
	}
}

func TestExclusiveViewerRFBBytesAndShutdown(t *testing.T) {
	ts, backend, cancel := testRelay(t)
	done := make(chan error, 2)
	ready := make(chan struct{}, 2)
	go func() {
		for range 2 {
			c, err := backend.Accept()
			if err == nil {
				err = syntheticRFB(c, ready)
				_ = c.Close()
			}
			done <- err
		}
	}()
	ws := dial(t, ts, ts.URL, 101)
	defer ws.Close()
	if ws.Subprotocol() != "binary" {
		t.Fatalf("subprotocol %q", ws.Subprotocol())
	}
	dial(t, ts, ts.URL, http.StatusConflict)
	rfbClient(t, ws)
	awaitReady(t, ready)
	_ = ws.Close()
	awaitRFB(t, done)

	// The second dial may see the first goroutine exiting, but cannot be
	// admitted until the old viewer and TCP socket are both closed.
	d := websocket.Dialer{HandshakeTimeout: time.Second, Subprotocols: []string{"binary"}}
	deadline := time.Now().Add(time.Second)
	var other *websocket.Conn
	for {
		c, res, err := d.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), http.Header{"Origin": {ts.URL}})
		if err == nil {
			other = c
			break
		}
		if res != nil {
			_ = res.Body.Close()
		}
		if res == nil || res.StatusCode != http.StatusConflict || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	defer other.Close()
	rfbClient(t, other)
	awaitReady(t, ready)
	cancel()
	_ = other.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := other.ReadMessage(); err == nil {
		t.Fatal("WebSocket survived console stop")
	}
	awaitRFB(t, done)
	dial(t, ts, ts.URL, http.StatusServiceUnavailable)
}

var rfbVersion = []byte("RFB 003.008\n")
var rfbInit = []byte{0, 2, 0, 1, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 3, 't', 's', 't'}
var rfbKey = []byte{4, 1, 0, 0, 0, 0, 0, 0x61}
var rfbRequest = []byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 1}
var rfbUpdate = []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1, 0, 0, 0, 0, 0, 0, 255, 0, 0, 255, 0, 0}

func syntheticRFB(c net.Conn, ready chan<- struct{}) error {
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	for _, phase := range []struct{ out, in []byte }{
		{rfbVersion, rfbVersion},
		{[]byte{1, 1}, []byte{1}},       // RFB 3.8 security negotiation
		{[]byte{0, 0, 0, 0}, []byte{1}}, // security accepted; shared ClientInit
		{rfbInit, rfbRequest},
		{rfbUpdate, rfbKey},
	} {
		if n, err := c.Write(phase.out); err != nil || n != len(phase.out) {
			return fmt.Errorf("backend write: %d %v", n, err)
		}
		got := make([]byte, len(phase.in))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, phase.in) {
			return fmt.Errorf("backend got %x, wanted %x, err %v", got, phase.in, err)
		}
	}
	ready <- struct{}{}
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		return fmt.Errorf("expected backend EOF at disconnect: %v", err)
	}
	return nil
}

func rfbClient(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	for _, phase := range []struct{ in, out []byte }{
		{rfbVersion, rfbVersion},
		{[]byte{1, 1}, []byte{1}},
		{[]byte{0, 0, 0, 0}, []byte{1}},
		{rfbInit, rfbRequest},
		{rfbUpdate, rfbKey},
	} {
		var got []byte
		for len(got) < len(phase.in) {
			kind, b, err := ws.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage {
				t.Fatalf("reading RFB binary frame: %v", err)
			}
			got = append(got, b...)
		}
		if !bytes.Equal(got, phase.in) {
			t.Fatalf("browser got %x; wanted %x", got, phase.in)
		}
		if err := ws.WriteMessage(websocket.BinaryMessage, phase.out); err != nil {
			t.Fatal(err)
		}
	}
}

func awaitRFB(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RFB backend did not exit")
	}
}

func awaitReady(t *testing.T, ready <-chan struct{}) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("RFB backend did not complete the handshake and key exchange")
	}
}
