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

type webService struct {
	url      string
	http     *http.Server
	listener net.Listener
	shells   io.Closer
	done     chan struct{}
}

func prepareWebService(ctx context.Context, token, dir string, prefs settings.Settings) (*webService, error) {
	if os.Getenv("WEB_MCP_CONSOLE") != "1" {
		return nil, nil
	}
	rawPort := os.Getenv("WEB_MCP_CONSOLE_PORT")
	if rawPort == "" {
		rawPort = "8766"
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("WEB_MCP_CONSOLE_PORT must be between 1 and 65535")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("web console listen: %w", err)
	}
	s := &webService{listener: ln, url: "http://" + ln.Addr().String() + "/console/", done: make(chan struct{})}
	ready := false
	defer func() {
		if !ready {
			ln.Close()
			if s.shells != nil {
				_ = s.shells.Close()
			}
		}
	}()
	cfg := webconsole.Config{Token: token, ListenAddr: ln.Addr().String(), PublicOrigin: os.Getenv("WEB_MCP_CONSOLE_ORIGIN")}
	// CheckOrigin is satisfied only after webconsole has validated the exact
	// Origin, Host and atomically redeemed a one-use grant. No other mount.
	guarded := func(*http.Request) bool { return true }
	if os.Getenv("WEB_MCP_CONSOLE_TERMINAL") != "0" {
		workspace, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		h, err := terminal.New(terminal.Config{Workspace: workspace, Shell: prefs.Shell, CheckOrigin: guarded})
		if err != nil {
			return nil, fmt.Errorf("web terminal: %w", err)
		}
		cfg.Terminal = h
		s.shells = h
	}
	if target := os.Getenv("WEB_MCP_CONSOLE_VNC_TARGET"); target != "" {
		h, err := vnc.New(vnc.Config{Target: target, Context: ctx, CheckOrigin: guarded})
		if err != nil {
			return nil, fmt.Errorf("web VNC: %w", err)
		}
		cfg.VNC = h
		cfg.VNCAssets = vnc.Assets()
	}
	if cfg.Terminal == nil && cfg.VNC == nil {
		return nil, errors.New("web console has no enabled service")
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
	// Close the listener before cleaning up detached terminals so no new
	// process can race in during shutdown; the parent context is canceled.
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
