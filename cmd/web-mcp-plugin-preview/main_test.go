package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPreviewOnlyProvidesConnectionStatus(t *testing.T) {
	for _, reachable := range []bool{false, true} {
		t.Run(map[bool]string{true: "reachable", false: "unreachable"}[reachable], func(t *testing.T) {
			s := httptest.NewServer(preview(func(context.Context) bool { return reachable }))
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client := mcp.NewClient(&mcp.Implementation{Name: "preview-test", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
				Endpoint: s.URL + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			list, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(list.Tools) != 1 || list.Tools[0].Name != "web_mcp_connection_status" || !list.Tools[0].Annotations.ReadOnlyHint {
				t.Fatalf("unexpected advertised tool surface: %+v", list.Tools)
			}
			call, err := session.CallTool(ctx, &mcp.CallToolParams{Name: list.Tools[0].Name, Arguments: map[string]any{}})
			if err != nil {
				t.Fatal(err)
			}
			if call.IsError {
				t.Fatal("connection status returned an MCP tool error")
			}
			data, err := json.Marshal(call.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if want, _ := json.Marshal(statusResult{Reachable: reachable}); string(data) != string(want) {
				t.Fatalf("response %s, want %s", data, want)
			}
		})
	}
}
