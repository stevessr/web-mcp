package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stevessr/web-mcp/internal/server"
)

func TestPreviewProcessTracksRuntime(t *testing.T) {
	binary := os.Getenv("WEB_MCP_TEST_PREVIEW_BINARY")
	if binary == "" {
		t.Skip("requires a built plugin preview binary")
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	ready, stopWaiting := context.WithTimeout(ctx, 5*time.Second)
	defer stopWaiting()
	dial := net.Dialer{Timeout: 150 * time.Millisecond}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		conn, err := dial.DialContext(ready, "tcp", previewAddress)
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case <-ready.Done():
			t.Fatalf("plugin preview never listened on loopback: %v", err)
		case <-tick.C:
		}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "preview-process-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             "http://" + previewAddress + "/mcp",
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const tool = "web_mcp_connection_status"
	if len(list.Tools) != 1 || list.Tools[0].Name != tool {
		t.Fatal("unexpected tool surface on the actual preview process")
	}

	assertStatus := func(phase string, want bool) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("%s: MCP status tool returned an error", phase)
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var status struct {
			Reachable *bool `json:"console_port_reachable"`
		}
		if err := json.Unmarshal(raw, &status); err != nil || status.Reachable == nil || *status.Reachable != want {
			t.Fatalf("%s: got %s, want console_port_reachable=%t, error=%v", phase, raw, want, err)
		}
		t.Logf("%s: console_port_reachable=%t", phase, want)
	}

	assertStatus("before runtime start", false)
	runtime, err := server.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Stop()
	assertStatus("runtime listening", true)
	if history := runtime.Engine.Gate.History(); len(history) != 0 {
		t.Fatal("plugin probe invoked a runtime tool")
	}
	runtime.Stop()
	assertStatus("after runtime stop", false)
}
