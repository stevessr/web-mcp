package runtime

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestShellCompatibility(t *testing.T) {
	cases := []struct{ shell, assign, read string }{
		{"sh", "WM_TEST=web_mcp_value", "printf '%s' \"$WM_TEST\""},
		{"bash", "WM_TEST=web_mcp_value", "printf '%s' \"$WM_TEST\""},
		{"fish", "set -g WM_TEST web_mcp_value", "printf '%s' $WM_TEST"},
		{"pwsh", "$global:WM_TEST = 'web_mcp_value'", "[Console]::WriteLine($global:WM_TEST)"},
	}
	for _, tc := range cases {
		t.Run(tc.shell, func(t *testing.T) {
			if _, err := exec.LookPath(tc.shell); err != nil {
				t.Skipf("%s unavailable", tc.shell)
			}
			var p sessions
			defer p.close()
			dir := t.TempDir()
			run := func(src string) (Result, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				return p.run(ctx, dir, tc.shell, src)
			}
			if out, err := run(tc.assign); err != nil || out.ExitCode != 0 {
				t.Fatalf("assign: %+v %v", out, err)
			}
			if out, err := run(tc.read); err != nil || out.ExitCode != 0 || !strings.Contains(out.Output, "web_mcp_value") {
				t.Fatalf("read: %+v %v", out, err)
			}
			if !p.reset() {
				t.Fatal("reset failed")
			}
			if out, err := run(tc.read); err != nil || strings.Contains(out.Output, "web_mcp_value") {
				t.Fatalf("reset: %+v %v", out, err)
			}
		})
	}
}

func TestSessionIdleExpiry(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh unavailable")
	}
	p := sessions{idle: 100 * time.Millisecond}
	defer p.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.run(ctx, t.TempDir(), "sh", "WM_TEST=hello"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p.status() == "No retained shell" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("retained session did not expire")
}

func TestSessionStatusNonblocking(t *testing.T) {
	var p sessions
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status() != "Retained shell busy" {
		t.Fatal("unexpected busy state")
	}
}

func TestRetainedFishMultilineAndStdin(t *testing.T) {
	if _, err := exec.LookPath("fish"); err != nil {
		t.Skip("fish unavailable")
	}
	var p sessions
	defer p.close()
	dir := t.TempDir()
	run := func(src string) (Result, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return p.run(ctx, dir, "fish", src)
	}
	first := `set -g WM_TEST "a'b\\c"
if read --local unwanted; echo unexpected; else; echo stdin-closed; end
false`
	out, err := run(first)
	if err != nil || out.ExitCode != 1 || out.Output != "stdin-closed\n" {
		t.Fatalf("multiline: %+v %v", out, err)
	}
	out, err = run(`printf '%s' "$WM_TEST"`)
	if err != nil || out.ExitCode != 0 || out.Output != `a'b\c` {
		t.Fatalf("retained state: %+v %v", out, err)
	}
	if _, err := run("echo left\x00echo right"); err == nil {
		t.Fatal("accepted a NUL in a record")
	}
}

func TestRetainedPowerShellMultiline(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh unavailable")
	}
	var p sessions
	defer p.close()
	dir := t.TempDir()
	run := func(src string) (Result, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return p.run(ctx, dir, "pwsh", src)
	}

	out, err := run(`$wm_text = @'
猫
line 2
'@
if ($wm_text) {
    Write-Output "first"
}`)
	if err != nil || out.ExitCode != 0 || strings.TrimSpace(out.Output) != "first" {
		t.Fatalf("multiline: %+v %v", out, err)
	}
	out, err = run(`[Console]::Write(($wm_text -replace '\r?\n', '|'))`)
	if err != nil || out.ExitCode != 0 || out.Output != "猫|line 2" {
		t.Fatalf("retained state: %+v %v", out, err)
	}
	out, err = run(`throw 'expected-error'`)
	if err != nil || out.ExitCode != 1 || !strings.Contains(out.Output, "expected-error") {
		t.Fatalf("terminating error: %+v %v", out, err)
	}
	out, err = run(`[Console]::Write("after-error")`)
	if err != nil || out.ExitCode != 0 || out.Output != "after-error" {
		t.Fatalf("recovery: %+v %v", out, err)
	}
}
