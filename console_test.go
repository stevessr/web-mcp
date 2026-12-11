package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/stevessr/web-mcp/internal/runtime"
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
