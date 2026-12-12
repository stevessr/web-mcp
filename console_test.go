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

type testModelReviewer struct {
	in  chan string
	out chan bool
}

func (m *testModelReviewer) Review(ctx context.Context, text string) (bool, error) {
	select {
	case m.in <- text:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case v := <-m.out:
		return v, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
func (*testModelReviewer) Close()                      {}
func (*testModelReviewer) Probe(context.Context) error { return nil }

func TestConsoleExplicitModelReviewDoesNotDecide(t *testing.T) {
	var c *console
	screen := ui.NewTester(func() {
		c = newConsole("", settings.Default(), nil)
		c.render()
	}, 760, 690)
	defer screen.Close()
	var e runtime.Engine
	c.srv = &server.Server{Engine: &e}
	m := &testModelReviewer{in: make(chan string, 1), out: make(chan bool, 1)}
	c.model = m
	c.modelConfigured.Set(true)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.Gate.Approve(ctx, "write", runtime.WriteArgs{Path: "notes.txt", Content: "demo"}, func(context.Context) (runtime.Result, error) {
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
			t.Fatal("no request")
		case <-time.After(time.Millisecond):
		}
	}
	c.refresh()
	for _, button := range []string{"审批与活动", "查看待审批请求"} {
		if err := screen.Click(button); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-m.in:
		t.Fatal("ordinary review ran the model automatically")
	default:
	}
	if err := screen.Click("用离线模型复核"); err != nil {
		t.Fatal(err)
	}
	select {
	case in := <-m.in:
		r, _ := e.Gate.PendingReview()
		if in != r.Detail {
			t.Fatal("model received a different request")
		}
	case <-ctx.Done():
		t.Fatal("no model job")
	}
	m.out <- true
	for c.modelBusy.Peek() {
		c.refresh()
		select {
		case <-ctx.Done():
			t.Fatal("no model result")
		case <-time.After(time.Millisecond):
		}
	}
	if !strings.Contains(c.modelMessage.Peek(), "可能夹带") || !c.reviewed.Peek() {
		t.Fatal("the warning should be shown without changing manual review")
	}
	if r, ok := e.Gate.PendingReview(); !ok || c.shown != r.ID {
		t.Fatal("a model alert decided or replaced the request")
	}
	c.decide(false)
	if <-done == nil || c.modelMessage.Peek() != "" {
		t.Fatal("local denial did not clear model state")
	}
}

func TestConsoleDropsResultForAnotherRequest(t *testing.T) {
	c := newConsole("", settings.Default(), nil)
	c.shown = "new"
	old := make(chan modelResult, 1)
	old <- modelResult{id: "old", warn: true}
	c.modelDone = old
	c.refreshModel("new")
	if c.modelMessage.Peek() != "" {
		t.Fatal("old warning displayed for another request")
	}
}

func TestOfflineModelSetupExplainsMissingOrRelativePaths(t *testing.T) {
	for _, tc := range []struct{ name, python, dir, want string }{
		{"disabled", "", "", "未启用"},
		{"relative Python", "bin/python", "", "WEB_MCP_MODEL_PYTHON 未填写或不是绝对路径"},
		{"relative model directory", t.TempDir(), "models", "WEB_MCP_MODEL_DIR 未填写或不是绝对路径"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WEB_MCP_MODEL_PYTHON", tc.python)
			t.Setenv("WEB_MCP_MODEL_DIR", tc.dir)
			var c *console
			screen := ui.NewTester(func() {
				c = newConsole("", settings.Default(), nil)
				c.configureModel()
				c.render()
			}, 760, 690)
			defer screen.Close()
			if err := screen.Click("设置"); err != nil {
				t.Fatal(err)
			}
			if got := c.modelSetupMessage.Peek(); !strings.Contains(got, tc.want) {
				t.Fatalf("setup message = %q, missing %q", got, tc.want)
			}
			if _, ok := screen.Find(c.modelSetupMessage.Peek()); !ok {
				t.Fatal("setup message not displayed")
			}
			if c.model != nil || c.modelConfigured.Peek() || c.srv != nil {
				t.Fatal("invalid paths should not start a model or MCP")
			}
		})
	}
}

func TestConsoleShowsEffectiveApprovalDeadlineAndClearsOnCancel(t *testing.T) {
	e, err := runtime.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.Gate.Approve(ctx, "read", runtime.ReadArgs{Path: "notes.txt"}, func(context.Context) (runtime.Result, error) {
			t.Error("action ran without approval")
			return runtime.Result{}, nil
		})
		done <- err
	}()
	c := newConsole("", settings.Default(), nil)
	c.srv = &server.Server{Engine: e}
	for {
		if id, _, deadline := e.Gate.SnapshotWithDeadline(); id != "" {
			want, _ := ctx.Deadline()
			if !deadline.Equal(want) {
				t.Fatalf("effective deadline = %v, want %v", deadline, want)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("approval not published")
		case <-time.After(time.Millisecond):
		}
	}
	c.refresh()
	if got := c.pending.Peek(); !strings.Contains(got, "剩余 ") || strings.Contains(got, "45") {
		t.Fatalf("incorrect countdown: %q", got)
	}
	c.review()
	if !c.reviewed.Peek() {
		t.Fatal("request should be reviewable")
	}
	cancel()
	c.refresh()
	if c.reviewed.Peek() || c.waiting.Peek() || c.shown != "" {
		t.Fatal("operator can still see active decision controls after cancellation")
	}
	if err := <-done; err != context.Canceled {
		t.Fatalf("request result = %v", err)
	}
}
