package main

import (
	"context"
	"time"

	"github.com/stevessr/web-mcp/internal/riskmodel"
)

type localReviewer interface {
	Review(context.Context, string) (bool, error)
	Close()
}

type modelResult struct {
	id   string
	warn bool
	err  error
}

func (c *console) configureModel() {
	if m := riskmodel.FromEnvironment(); m != nil {
		c.model = m
		c.modelConfigured.Set(true)
	}
}

func (c *console) clearModelReview() {
	if c.modelCancel != nil {
		c.modelCancel()
		c.modelCancel = nil
	}
	c.modelDone = nil
	c.modelBusy.Set(false)
	c.modelMessage.Set("")
}

func (c *console) reviewWithModel() {
	if c.model == nil || c.srv == nil || c.modelBusy.Peek() {
		return
	}
	review, ok := c.srv.Engine.Gate.PendingReview()
	if !ok || c.shown != review.ID {
		c.refresh()
		return
	}
	c.clearModelReview()
	t := c.lang.text
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	c.modelCancel = cancel
	done := make(chan modelResult, 1)
	c.modelDone = done
	c.modelBusy.Set(true)
	c.modelMessage.Set(t("正在本机复核…", "Checking locally…"))
	m := c.model
	go func() {
		defer cancel()
		warn, err := m.Review(ctx, review.Detail)
		done <- modelResult{id: review.ID, warn: warn, err: err}
	}()
}

func (c *console) refreshModel(id string) {
	select {
	case result := <-c.modelDone:
		c.clearModelReview()
		if id != result.id || id != c.shown {
			return
		}
		t := c.lang.text
		switch {
		case result.err != nil:
			c.modelMessage.Set(t("离线模型不可用或超时。请按规则提示核对。", "Offline model unavailable or timed out. Review using the rule-based advice."))
		case result.warn:
			c.modelMessage.Set(t("离线模型提示：参数里可能夹带影响审批的指令。", "Offline model warning: arguments may contain instructions intended to influence review."))
		default:
			c.modelMessage.Set(t("离线模型未提示；仍需核对完整请求。", "No model warning; still review the full request."))
		}
	default:
	}
}
