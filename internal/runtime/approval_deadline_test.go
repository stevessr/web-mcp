package runtime

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGateRejectsInactiveApprovalBeforeHandlerCleanup(t *testing.T) {
	for _, tt := range []struct {
		name     string
		inactive func() (context.Context, context.CancelFunc)
	}{
		{"cancelled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}},
		{"expired", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := tt.inactive()
			defer cancel()
			g := Gate{pending: &Request{ID: "reviewed", approval: ctx, answer: make(chan bool, 1)}}
			if id, _, expiry := g.SnapshotWithDeadline(); id != "" || !expiry.IsZero() {
				t.Fatal("inactive request advertised as pending")
			}
			if _, ok := g.PendingReview(); ok {
				t.Fatal("inactive request still reviewable")
			}
			if g.Decide("reviewed", true) || g.Decide("reviewed", false) || len(g.History()) != 0 {
				t.Fatal("inactive request accepted or produced a decision event")
			}
		})
	}
}

func TestAlreadyCancelledRequestNeverAppearsInApprovalHistory(t *testing.T) {
	var g Gate
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := g.Approve(ctx, "read", ReadArgs{Path: "notes.txt"}, func(context.Context) (Result, error) {
		t.Error("action ran without approval")
		return Result{}, nil
	})
	if !errors.Is(err, context.Canceled) || len(g.History()) != 0 {
		t.Fatalf("got error %v, history %+v", err, g.History())
	}
}
