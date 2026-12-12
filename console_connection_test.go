package main

import (
	"strings"
	"testing"

	"github.com/stevessr/web-mcp/internal/settings"
)

func TestLocalConnectionCheckDropsLateResult(t *testing.T) {
	c := newConsole("", settings.Default(), nil)
	done := make(chan connectionCheck, 1)
	c.checkDone = done
	c.checkBusy.Set(true)
	c.clearConnectionCheck()
	done <- connectionCheck{count: 5}
	c.updateConnectionCheck()
	if c.checkBusy.Peek() || c.checkStatus.Peek() != "" {
		t.Fatal("stopped service displayed a stale result")
	}

	c.checkDone = done
	c.checkBusy.Set(true)
	c.updateConnectionCheck()
	if c.checkBusy.Peek() || !strings.Contains(c.checkStatus.Peek(), "发现 5 个工具") {
		t.Fatal("fresh result did not display tool discovery")
	}
	if c.showToken.Peek() || c.waiting.Peek() {
		t.Fatal("diagnostic enabled token visibility or approval")
	}
}
