package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidation(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"pwsh", "sh", "bash", "fish"} {
		if err := (Settings{Shell: shell}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Settings{Shell: "unknown"}).Validate(); err == nil {
		t.Fatal("unknown shell accepted")
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "web-mcp", "settings.json")
	got, err := loadFile(p)
	if err != nil || got != Default() {
		t.Fatalf("missing: %+v %v", got, err)
	}
	for _, want := range []Settings{{Shell: "bash", Persistent: true}, {Shell: "fish", Persistent: false}} {
		if err := saveFile(p, want); err != nil {
			t.Fatal(err)
		}
		got, err := loadFile(p)
		if err != nil || got != want {
			t.Fatalf("round trip: %+v %v", got, err)
		}
	}
	if err := saveFile(p, Settings{Shell: "invalid"}); err == nil {
		t.Fatal("invalid save accepted")
	}
	got, err = loadFile(p)
	if err != nil || got != (Settings{Shell: "fish"}) {
		t.Fatalf("valid settings lost: %+v %v", got, err)
	}
}
func TestMalformedSettingsFailClosed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	for _, data := range []string{`{"shell":"bash","persistent":true,"extra":1}`, `{"shell":"bash","persistent":true} {}`, `{"shell":"invalid","persistent":true}`, strings.Repeat(" ", 17000)} {
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := loadFile(p)
		if err == nil || got != Default() || got.Persistent {
			t.Fatalf("unsafe fallback: %+v %v", got, err)
		}
	}
}

func TestIdleTimeoutValidation(t *testing.T) {
	for _, v := range []int{-1, 1, 29, 121, 3600} {
		if err := (Settings{Shell: "sh", IdleSeconds: v}).Validate(); err == nil {
			t.Fatalf("accepted %d", v)
		}
	}
	for _, v := range []int{0, 30, 60, 120} {
		s := Settings{Shell: "sh", IdleSeconds: v}
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		want := v
		if want == 0 {
			want = 120
		}
		if int(s.IdleTimeout().Seconds()) != want {
			t.Fatalf("wrong timeout: %v", s.IdleTimeout())
		}
	}
}

func TestRememberedConnectionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	want := Settings{
		Shell: "fish", IdleSeconds: 60,
		Workspace:    filepath.Join(dir, "work space"),
		TunnelDomain: "https://mcp.example.invalid",
		TunnelConfig: filepath.Join(dir, "tunnel.yml"),
		TunnelName:   "dev",
	}
	if err := saveFile(p, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadFile(p)
	if err != nil || got != want {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	want.TunnelDomain = "https://user:secret@mcp.example.invalid"
	if err := saveFile(p, want); err == nil {
		t.Fatal("stored a URL with credentials")
	}
	restored, err := loadFile(p)
	if err != nil || restored != got {
		t.Fatalf("prior settings lost: %+v %v", restored, err)
	}
}

func TestPersistOnlyWebDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	want := Settings{Shell: "sh", WebPort: 9876, WebVNCTarget: "[::1]:5900", WebVNCOnly: true}
	if err := saveFile(p, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadFile(p)
	if err != nil || got != want || got.WebConsolePort() != 9876 {
		t.Fatalf("web defaults not retained: %+v %v", got, err)
	}
	old := Settings{Shell: "sh"}
	if err := saveFile(p, old); err != nil {
		t.Fatal(err)
	}
	if got, err := loadFile(p); err != nil || got.WebConsolePort() != 8766 {
		t.Fatalf("invalid fallback port: %+v %v", got, err)
	}
	for _, target := range []string{"0.0.0.0:5900", "8.8.8.8:5900", "127.0.0.1:0", "example.test:5900", "http://127.0.0.1:5900"} {
		if ValidateWebOptions(8766, target) == nil {
			t.Errorf("accepted %q", target)
		}
	}
	for _, port := range []int{0, -1, 65536} {
		if ValidateWebOptions(port, "") == nil {
			t.Errorf("accepted %d", port)
		}
	}
}
