package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/stevessr/web-mcp/internal/settings"
	"github.com/stevessr/web-mcp/internal/webconsole"
	"github.com/stevessr/web-mcp/internal/webconsole/terminal"
	"github.com/stevessr/web-mcp/internal/webconsole/vnc"
)

// WebOptions configures one independent, operator-started web listener.
// None of these options turns on the existing MCP tunnel.
type WebOptions struct {
	Port      int
	VNCTarget string
	Terminal  bool
}

type webService struct {
	url      string
	http     *http.Server
	listener net.Listener
	shells   io.Closer
	cancel   context.CancelFunc
	done     chan struct{}
}

func webEnvOptions() (WebOptions, string, bool, error) {
	if os.Getenv("WEB_MCP_CONSOLE") != "1" {
		return WebOptions{}, "", false, nil
	}
	rawPort := os.Getenv("WEB_MCP_CONSOLE_PORT")
	if rawPort == "" {
		rawPort = "8766"
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return WebOptions{}, "", false, errors.New("WEB_MCP_CONSOLE_PORT must be between 1 and 65535")
	}
	opts := WebOptions{Port: port, VNCTarget: os.Getenv("WEB_MCP_CONSOLE_VNC_TARGET"), Terminal: os.Getenv("WEB_MCP_CONSOLE_TERMINAL") != "0"}
	return opts, os.Getenv("WEB_MCP_CONSOLE_ORIGIN"), true, nil
}

// StartWebConsole is a deliberate local action while MCP is already running.
// A desktop start always stays loopback-only; only opt-in process configuration
// can authorize an additional HTTPS reverse-proxy origin.
func (s *Server) StartWebConsole(opts WebOptions) (string, error) {
	return s.startWebConsole(opts, "")
}

func (s *Server) startWebConsole(opts WebOptions, origin string) (string, error) {
	s.webMu.Lock()
	defer s.webMu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return "", errors.New("MCP service is stopped")
	}
	if s.web != nil {
		return "", errors.New("web console already running")
	}
	web, err := prepareWebService(s.ctx, s.Token, s.workspace, s.shell, opts, origin)
	if err != nil {
		return "", err
	}
	s.web = web
	web.start()
	return web.url, nil
}

func (s *Server) WebConsoleURL() string {
	s.webMu.Lock()
	defer s.webMu.Unlock()
	if s.web == nil {
		return ""
	}
	return s.web.url
}

// StopWebConsole ends the browser listeners, all managed PTYs and VNC without
// stopping MCP or rotating its credential. Old one-use grants are discarded.
func (s *Server) StopWebConsole() {
	s.webMu.Lock()
	defer s.webMu.Unlock()
	if s.web != nil {
		s.web.stop()
		s.web = nil
	}
}

func prepareWebService(parent context.Context, token, dir, shell string, opts WebOptions, origin string) (*webService, error) {
	if err := settings.ValidateWebOptions(opts.Port, opts.VNCTarget); err != nil {
		return nil, err
	}
	if !opts.Terminal && opts.VNCTarget == "" {
		return nil, errors.New("enable a terminal or specify a local VNC server")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(opts.Port)))
	if err != nil {
		return nil, fmt.Errorf("web console listen: %w", err)
	}
	ctx, cancel := context.WithCancel(parent)
	s := &webService{listener: ln, url: "http://" + ln.Addr().String() + "/console/", cancel: cancel, done: make(chan struct{})}
	ready := false
	defer func() {
		if !ready {
			cancel()
			ln.Close()
			if s.shells != nil {
				_ = s.shells.Close()
			}
		}
	}()
	cfg := webconsole.Config{Token: token, ListenAddr: ln.Addr().String(), PublicOrigin: origin}
	// CheckOrigin is satisfied only after webconsole has validated the exact
	// Origin, Host and atomically redeemed a one-use grant. No other mount.
	guarded := func(*http.Request) bool { return true }
	if opts.Terminal {
		workspace, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		h, err := terminal.New(terminal.Config{Workspace: workspace, Shell: shell, CheckOrigin: guarded})
		if err != nil {
			return nil, fmt.Errorf("web terminal: %w", err)
		}
		cfg.Terminal = h
		s.shells = h
	}
	if target := opts.VNCTarget; target != "" {
		h, err := vnc.New(vnc.Config{Target: target, Context: ctx, CheckOrigin: guarded})
		if err != nil {
			return nil, fmt.Errorf("web VNC: %w", err)
		}
		cfg.VNC = h
		cfg.VNCAssets = vnc.Assets()
	}
	h, err := webconsole.New(cfg)
	if err != nil {
		return nil, err
	}
	s.http = &http.Server{
		Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	ready = true
	return s, nil
}

func (s *webService) start() {
	if s == nil {
		return
	}
	go func() { defer close(s.done); _ = s.http.Serve(s.listener) }()
}

func (s *webService) stop() {
	if s == nil {
		return
	}
	// Cancel hijacked connections before closing the HTTP listener. This
	// child context is independent of the MCP service and its approvals.
	s.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.http.Shutdown(ctx) != nil {
		_ = s.http.Close()
	}
	<-s.done
	if s.shells != nil {
		_ = s.shells.Close()
	}
}
