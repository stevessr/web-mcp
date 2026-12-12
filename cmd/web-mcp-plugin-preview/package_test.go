package main

import (
	"archive/zip"
	"encoding/json"
	"io/fs"
	"os"
	"testing"
)

func TestPreviewPluginPackage(t *testing.T) {
	path := os.Getenv("WEB_MCP_TEST_PLUGIN_ZIP")
	if path == "" {
		t.Skip("requires a packaged plugin ZIP")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()

	files := map[string][]byte{}
	for _, f := range z.File {
		switch f.Name {
		case "plugin.json", "mcp.json", "README.md":
		default:
			t.Fatalf("unexpected file in the preview bundle: %q", f.Name)
		}
		if _, found := files[f.Name]; found {
			t.Fatalf("duplicate file: %q", f.Name)
		}
		b, err := fs.ReadFile(z, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = b
	}
	if len(files) != 3 {
		t.Fatalf("expected three root files, got %d", len(files))
	}

	var manifest struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(files["plugin.json"], &manifest); err != nil || manifest.Name != "web-mcp-diagnostics" {
		t.Fatalf("unexpected plugin name %q: %v", manifest.Name, err)
	}
	var mcpConfig struct {
		Servers map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(files["mcp.json"], &mcpConfig); err != nil {
		t.Fatal(err)
	}
	s := mcpConfig.Servers[manifest.Name]
	if len(mcpConfig.Servers) != 1 || s.Type != "streamable-http" ||
		s.URL != "https://web-mcp-diagnostics.example.invalid/mcp" {
		t.Fatal("preview bundle must point only to the reserved placeholder URL")
	}
}
