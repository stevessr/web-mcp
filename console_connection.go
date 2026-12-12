package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stevessr/web-mcp/internal/server"
)

type connectionCheck struct {
	count int
	err   error
}

func (c *console) clearConnectionCheck() {
	if c.checkCancel != nil {
		c.checkCancel()
		c.checkCancel = nil
	}
	c.checkDone = nil
	c.checkBusy.Set(false)
	c.checkStatus.Set("")
}

func (c *console) checkLocalConnection() {
	if c.srv == nil || c.checkBusy.Peek() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	done := make(chan connectionCheck, 1)
	srv := c.srv
	c.checkCancel, c.checkDone = cancel, done
	c.checkBusy.Set(true)
	c.checkStatus.Set(c.lang.text("正在检查本机 MCP…", "Checking local MCP…"))
	go func() {
		defer cancel()
		count, err := srv.CheckConnection(ctx)
		done <- connectionCheck{count, err}
	}()
}

func (c *console) updateConnectionCheck() {
	select {
	case result := <-c.checkDone:
		c.clearConnectionCheck()
		t := c.lang.text
		switch {
		case result.err == nil:
			c.checkStatus.Set(fmt.Sprintf(t("本机握手成功，发现 %d 个工具。未调用工具。", "Local handshake succeeded; found %d tools. None was called."), result.count))
		case errors.Is(result.err, context.DeadlineExceeded):
			c.checkStatus.Set(t("本机连接超时。请确认服务已启动。", "Local connection timed out. Make sure the service is running."))
		case errors.Is(result.err, server.ErrCheckTools):
			c.checkStatus.Set(t("本机握手成功，但无法读取工具列表。", "Local handshake succeeded, but the tool list could not be read."))
		default:
			c.checkStatus.Set(t("本机握手失败。请重启本机服务后重试。", "Local handshake failed. Restart the local service and retry."))
		}
	default:
	}
}
