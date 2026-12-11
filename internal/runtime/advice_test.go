package runtime

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestClassifyRequest(t *testing.T) {
	persistent := true
	for _, tc := range []struct {
		tool string
		args any
		want Advice
	}{
		{"read", ReadArgs{Path: "README.md"}, AdviceReadDisclosure},
		{"read", ReadArgs{Path: "config/.ENV.local"}, AdviceSensitivePath},
		{"read", ReadArgs{Path: `config\.SSH\hosts`}, AdviceSensitivePath},
		{"read", ReadArgs{Path: ".git/config"}, AdviceSensitivePath},
		{"read", ReadArgs{Path: "certificate.PEM"}, AdviceSensitivePath},
		{"write", WriteArgs{Path: "notes.md", Content: ".env"}, AdviceFileCreation},
		{"write", WriteArgs{Path: "key.p12"}, AdviceSensitivePath},
		{"sh", ShellArgs{Command: "echo hello"}, AdviceHostExecution},
		{"sh", ShellArgs{Command: "echo hello", Persistent: &persistent}, AdviceRetainedShell},
		{"exec", ExecArgs{Program: "git", Args: []string{"status"}}, AdviceHostExecution},
		{"node", NodeArgs{Runtime: "bun"}, AdviceHostExecution},
		{"node", NodeArgs{Runtime: "node"}, AdviceHostExecution},
		{"node", NodeArgs{Runtime: "moejs"}, AdviceEmbeddedCode},
		{"node", NodeArgs{Runtime: "unknown"}, AdviceUnknown},
		{"read", ExecArgs{Program: "git"}, AdviceUnknown},
		{"future-tool", ReadArgs{Path: ".env"}, AdviceUnknown},
	} {
		if got := classifyRequest(tc.tool, tc.args); got != tc.want {
			t.Errorf("%s %v: got %v, want %v", tc.tool, tc.args, got, tc.want)
		}
	}
}

func TestAdviceCannotDecideOrAuthorize(t *testing.T) {
	var g Gate
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	await := func() Review {
		t.Helper()
		for {
			if review, ok := g.PendingReview(); ok {
				return review
			}
			select {
			case <-ctx.Done():
				t.Fatal("no pending review")
			case <-time.After(time.Millisecond):
			}
		}
	}
	queue := func(path string) (<-chan error, <-chan struct{}) {
		done := make(chan error, 1)
		ran := make(chan struct{})
		go func() {
			_, err := g.Approve(ctx, "read", ReadArgs{Path: path}, func(context.Context) (Result, error) {
				close(ran)
				return Result{}, nil
			})
			done <- err
		}()
		return done, ran
	}

	done, ran := queue(".env")
	first := await()
	if first.Advice != AdviceSensitivePath || !strings.Contains(first.Detail, `"path": ".env"`) {
		t.Fatalf("bad review: %+v", first)
	}
	select {
	case err := <-done:
		t.Fatalf("classifier resolved request: %v", err)
	default:
	}
	if !g.Decide(first.ID, false) || <-done == nil {
		t.Fatal("local denial did not take effect")
	}
	select {
	case <-ran:
		t.Fatal("denied action ran")
	default:
	}

	done, ran = queue("README.md")
	next := await()
	if next.Advice != AdviceReadDisclosure || g.Decide(first.ID, true) {
		t.Fatal("a stale review could approve a new request or retained old advice")
	}
	if !g.Decide(next.ID, true) || <-done != nil {
		t.Fatal("local approval did not take effect")
	}
	<-ran
	if _, ok := g.PendingReview(); ok {
		t.Fatal("completed request retained review")
	}
}
