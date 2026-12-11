package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/stevessr/web-mcp/internal/runtime"
	"github.com/stevessr/web-mcp/internal/server"
	"github.com/stevessr/web-mcp/internal/settings"
)

func TestConsoleTabsAndLanguages(t *testing.T) {
	for _, tc := range []struct {
		lang                                 consoleLanguage
		title, approval, review, prefs, save string
	}{
		{"", "Web-MCP 本机控制台", "审批与活动", "查看待审批请求", "设置", "保存设置"},
		{"en", "Web-MCP Local Console", "Approvals & activity", "Review pending request", "Settings", "Save settings"},
	} {
		t.Run(string(tc.lang), func(t *testing.T) {
			var c *console
			screen := ui.NewTester(func() {
				c = newConsole(tc.lang, settings.Settings{Shell: "sh"}, nil)
				c.render()
			}, 760, 690)
			defer screen.Close()
			want := func(label string) {
				t.Helper()
				if _, ok := screen.Find(label); !ok {
					t.Fatalf("%q is not visible", label)
				}
			}
			want(tc.title)
			if c.showToken.Peek() || c.reviewed.Peek() || c.running.Peek() {
				t.Fatal("console did not open private, unreviewed, and stopped")
			}
			if err := screen.Click(tc.approval); err != nil {
				t.Fatal(err)
			}
			want(tc.review)
			if err := screen.Click(tc.prefs); err != nil {
				t.Fatal(err)
			}
			want(tc.save)
		})
	}
}

func TestConsoleLocalizesStatesWithoutChangingIdentifiers(t *testing.T) {
	zh := consoleLanguage("zh-CN")
	if got := zh.diagnostics("fish: available\nmoejs: embedded"); got != "fish: 可用\nmoejs: 已内置" {
		t.Fatal(got)
	}
	if got := zh.shellStatus("Retained fish shell; idle expiry in 34s"); got != "保留 fish 会话，空闲 34s 后关闭" {
		t.Fatal(got)
	}
	got := zh.activity([]runtime.AuditEvent{{
		ID: "abcdef123456", State: "approved", Tool: "exec", Duration: time.Second,
	}})
	if !strings.Contains(got, "exec  已批准  [abcdef12]  1s") || strings.Contains(got, "3456") {
		t.Fatal(got)
	}
}

func TestConsoleRestoresConnectionSettingsWithoutStarting(t *testing.T) {
	prefs := settings.Settings{
		Shell: "sh", Workspace: t.TempDir(),
		TunnelDomain: "https://mcp.example.invalid", TunnelConfig: "named.yml", TunnelName: "dev",
	}
	c := newConsole("", prefs, nil)
	if c.dir.Peek() != prefs.Workspace || c.domain.Peek() != prefs.TunnelDomain ||
		c.config.Peek() != prefs.TunnelConfig || c.tunnelName.Peek() != prefs.TunnelName {
		t.Fatal("saved connection form was not restored")
	}
	if c.running.Peek() || c.tunnelRunning.Peek() || c.token.Peek() != "" || c.reviewed.Peek() {
		t.Fatal("restoring settings started a service, issued a token or enabled approval")
	}

	var disk settings.Settings
	c.writeSettings = func(next settings.Settings) error { disk = next; return nil }
	c.dir.Set(t.TempDir())
	c.rememberConnection(true, false)
	if disk.Workspace != c.dir.Peek() || disk.TunnelName != "dev" || disk.Shell != "sh" {
		t.Fatalf("workspace save overwrote unrelated preferences: %+v", disk)
	}
	c.shell.Set("fish")
	c.savePrefs()
	if disk.Shell != "fish" || disk.Workspace != c.dir.Peek() || disk.TunnelName != "dev" {
		t.Fatalf("Shell save overwrote connection settings: %+v", disk)
	}
}

func TestConsoleReviewsAdviceWithExactRequest(t *testing.T) {
	var c *console
	screen := ui.NewTester(func() {
		c = newConsole("", settings.Default(), nil)
		c.render()
	}, 760, 690)
	defer screen.Close()
	var e runtime.Engine
	c.srv = &server.Server{Engine: &e}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.Gate.Approve(ctx, "read", runtime.ReadArgs{Path: "private/.env"}, func(context.Context) (runtime.Result, error) {
			return runtime.Result{}, nil
		})
		done <- err
	}()
	for {
		if _, ok := e.Gate.PendingReview(); ok {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("request did not reach review")
		case <-time.After(time.Millisecond):
		}
	}
	c.refresh()
	if c.reviewed.Peek() || c.advice.Peek() != "" {
		t.Fatal("polling reviewed the request")
	}
	if err := screen.Click("审批与活动"); err != nil {
		t.Fatal(err)
	}
	if err := screen.Click("查看待审批请求"); err != nil {
		t.Fatal(err)
	}
	advice := c.lang.advice(runtime.AdviceSensitivePath)
	if _, ok := screen.Find(advice); !ok {
		t.Fatal("review did not display the local sensitive-path advice")
	}
	if !strings.Contains(c.request.Peek(), `"path": "private/.env"`) || strings.Contains(advice, "private/.env") {
		t.Fatal("advice must be separate from exact request JSON")
	}
	if err := screen.Click("拒绝当前请求"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || err.Error() != "local operator denied request" {
		t.Fatalf("expected explicit local denial, got %v", err)
	}
	if c.reviewed.Peek() || c.advice.Peek() != "" {
		t.Fatal("decided request still showing advice")
	}
}
