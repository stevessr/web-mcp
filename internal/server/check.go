package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	ErrCheckEndpoint  = errors.New("connection check requires the local MCP endpoint")
	ErrCheckHandshake = errors.New("local MCP handshake failed")
	ErrCheckTools     = errors.New("local MCP did not list tools")
)

type checkAuth struct {
	transport http.RoundTripper
	token     string
}

func (a checkAuth) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header.Set("Authorization", "Bearer "+a.token)
	return a.transport.RoundTrip(copy)
}

// CheckConnection exercises the actual SDK handshake and tool discovery only.
// It never invokes a tool, displays the token, follows a redirect, or uses a proxy.
func (s *Server) CheckConnection(ctx context.Context) (int, error) {
	target, err := url.Parse(s.URL)
	if err != nil || target.Scheme != "http" || target.Hostname() != "127.0.0.1" ||
		target.User != nil || target.Port() == "" || target.Path != "/mcp" || target.RawPath != "" ||
		target.RawQuery != "" || target.ForceQuery || target.Fragment != "" {
		return 0, ErrCheckEndpoint
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: checkAuth{transport: transport, token: s.Token},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	m := mcp.NewClient(&mcp.Implementation{Name: "web-mcp-local-check", Version: "1"}, nil)
	session, err := m.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: target.String(), HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrCheckHandshake
	}
	defer session.Close()
	result, err := session.ListTools(ctx, nil)
	if err != nil || len(result.Tools) == 0 {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrCheckTools
	}
	return len(result.Tools), nil
}
