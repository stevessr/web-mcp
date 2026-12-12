package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	previewAddress = "127.0.0.1:8766"
	consoleAddress = "127.0.0.1:8765"
)

type statusResult struct {
	Reachable bool `json:"console_port_reachable"`
}

func preview(probe func(context.Context) bool) http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "web-mcp-diagnostics", Version: "0.1.0"}, nil)
	no := false
	mcp.AddTool(s, &mcp.Tool{
		Name:        "web_mcp_connection_status",
		Description: "Check whether the local Web MCP desktop service port accepts connections. This does not check credentials or run a command.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, statusResult, error) {
		return nil, statusResult{Reachable: probe(ctx)}, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origins not supported", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		h.ServeHTTP(w, r)
	})
}

func consoleReachable(ctx context.Context) bool {
	dial := net.Dialer{Timeout: 500 * time.Millisecond}
	conn, err := dial.DialContext(ctx, "tcp", consoleAddress)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func main() {
	h := &http.Server{Addr: previewAddress, Handler: preview(consoleReachable),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second}
	fmt.Fprintln(os.Stderr, "Web MCP plugin preview: http://"+previewAddress+"/mcp")
	if err := h.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
