// Package vnc implements an exclusive WebSocket relay to an operator-selected
// loopback RFB server. The caller must authenticate and consume a fresh
// scope-bound grant before dispatching a request to this handler.
package vnc

import (
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	dialTimeout     = 3 * time.Second
	writeTimeout    = 10 * time.Second
	maxSession      = 8 * time.Hour
	pongTimeout     = 45 * time.Second
	pingInterval    = 20 * time.Second
	maxClientPacket = 1 << 20
	relayBuffer     = 32 << 10
	rfbBannerSize   = 12
)

type Config struct {
	// Target is an explicit numeric loopback IP and nonzero port. Remote
	// networks, hostnames, Unix paths and per-request target overrides are
	// intentionally unsupported.
	Target string

	// Context must be canceled when the enclosing console stops. HTTP server
	// Shutdown alone does not close hijacked WebSocket connections.
	Context context.Context

	// CheckOrigin defaults to a nonempty same-origin host check. A frontend
	// behind a trusted proxy that rewrites Host should pass its exact origin
	// validator; never trust an arbitrary forwarded host supplied by a client.
	CheckOrigin func(*http.Request) bool
}

type relay struct {
	target   string
	lifetime context.Context
	held     atomic.Bool
	upgrade  websocket.Upgrader
}

func New(cfg Config) (http.Handler, error) {
	addr, err := netip.ParseAddrPort(cfg.Target)
	if err != nil || !addr.Addr().Unmap().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return nil, errors.New("VNC target must be a numeric loopback address and nonzero port")
	}
	if cfg.Context == nil {
		return nil, errors.New("VNC service lifetime context is required")
	}
	origin := cfg.CheckOrigin
	if origin == nil {
		origin = sameOrigin
	}
	return &relay{
		target:   netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()).String(),
		lifetime: cfg.Context,
		upgrade: websocket.Upgrader{
			CheckOrigin:      origin,
			HandshakeTimeout: dialTimeout,
			ReadBufferSize:   relayBuffer,
			WriteBufferSize:  relayBuffer,
			Subprotocols:     []string{"binary"},
		},
	}, nil
}

func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	u, err := url.Parse(origins[0])
	if err != nil || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return u.Scheme == scheme && strings.EqualFold(u.Host, r.Host)
}

func (h *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "WebSocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	if !h.upgrade.CheckOrigin(r) {
		http.Error(w, "Origin not allowed", http.StatusForbidden)
		return
	}
	if h.lifetime.Err() != nil {
		http.Error(w, "VNC unavailable", http.StatusServiceUnavailable)
		return
	}
	// Check ownership before even dialing the configured backend.
	if !h.held.CompareAndSwap(false, true) {
		http.Error(w, "VNC already has a viewer", http.StatusConflict)
		return
	}
	defer h.held.Store(false)

	ctx, cancel := context.WithTimeout(r.Context(), maxSession)
	defer cancel()
	stopLifetime := context.AfterFunc(h.lifetime, cancel)
	defer stopLifetime()

	dialer := net.Dialer{Timeout: dialTimeout}
	tcp, err := dialer.DialContext(ctx, "tcp", h.target)
	if err != nil {
		http.Error(w, "VNC backend unavailable", http.StatusBadGateway)
		return
	}
	defer tcp.Close()
	stopBackend := context.AfterFunc(ctx, func() { _ = tcp.Close() })
	defer stopBackend()

	// RFB servers speak first. Confirm the protocol before upgrading so a
	// misconfigured local endpoint never receives WebSocket client bytes.
	banner, err := readRFBBanner(tcp)
	if ctx.Err() != nil || h.lifetime.Err() != nil {
		http.Error(w, "VNC unavailable", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, "VNC backend did not send a valid RFB banner", http.StatusBadGateway)
		return
	}
	ws, err := h.upgrade.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	ws.SetReadLimit(maxClientPacket)
	if err := ws.SetReadDeadline(time.Now().Add(pongTimeout)); err != nil {
		return
	}
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(pongTimeout))
	})
	stopBrowser := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stopBrowser()

	if err := ws.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, banner[:]); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		toBackend(tcp, ws)
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		toBrowser(ws, tcp)
	}()
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	remaining := 2
relayLoop:
	for {
		select {
		case <-ctx.Done():
			break relayLoop
		case <-done:
			remaining--
			break relayLoop
		case <-ping.C:
			// WriteControl may run concurrently with the single data writer.
			if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				break relayLoop
			}
		}
	}
	// Close both ends before waiting, so a silent or blocked peer cannot
	// keep the exclusive slot after its counterpart disconnects.
	_ = tcp.Close()
	_ = ws.Close()
	for ; remaining > 0; remaining-- {
		<-done
	}
}

func readRFBBanner(tcp net.Conn) ([rfbBannerSize]byte, error) {
	var banner [rfbBannerSize]byte
	if err := tcp.SetReadDeadline(time.Now().Add(dialTimeout)); err != nil {
		return banner, err
	}
	if _, err := io.ReadFull(tcp, banner[:]); err != nil {
		return banner, err
	}
	if string(banner[:4]) != "RFB " || banner[7] != '.' || banner[11] != '\n' {
		return banner, errors.New("invalid RFB version line")
	}
	for _, part := range [][]byte{banner[4:7], banner[8:11]} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return banner, errors.New("invalid RFB version digits")
			}
		}
	}
	return banner, tcp.SetReadDeadline(time.Time{})
}

func toBackend(tcp net.Conn, ws *websocket.Conn) {
	buf := make([]byte, relayBuffer)
	for {
		kind, msg, err := ws.NextReader()
		if err != nil || kind != websocket.BinaryMessage {
			return
		}
		for {
			n, readErr := msg.Read(buf)
			if n != 0 {
				if err := tcp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
					return
				}
				if written, err := tcp.Write(buf[:n]); err != nil || written != n {
					return
				}
			}
			if readErr != nil {
				if readErr != io.EOF {
					return
				}
				break
			}
		}
	}
}

func toBrowser(ws *websocket.Conn, tcp net.Conn) {
	buf := make([]byte, relayBuffer)
	for {
		n, readErr := tcp.Read(buf)
		if n != 0 {
			if err := ws.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
				return
			}
			if err := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
				return
			}
		}
		if readErr != nil {
			return
		}
	}
}

//go:embed assets/*
var assets embed.FS

// Assets serves the offline viewer and included notices. Mount underneath a
// fixed prefix with http.StripPrefix; this does not grant relay access.
func Assets() http.Handler {
	viewer, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err) // statically embedded directory
	}
	files := http.FileServer(http.FS(viewer))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Don't expose directory indexes or nested resources.
		path := "/" + strings.TrimPrefix(r.URL.Path, "/")
		switch path {
		case "/rfb.js", "/rfb.js.LEGAL.txt", "/LICENSE.txt", "/LICENSE.MPL-2.0", "/LICENSE.BSD-2-Clause", "/LICENSE.BSD-3-Clause", "/LICENSE.pako", "/NOTICE.md":
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if path == "/rfb.js" {
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			}
			files.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}
