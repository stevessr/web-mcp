// Package riskmodel adds an optional local warning. It has no approval API.
package riskmodel

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

//go:embed worker.py
var worker string

const MaxText = 4224

var errWorker = errors.New("offline reviewer unavailable")

type Client struct {
	mu     sync.Mutex
	launch func() *exec.Cmd
	proc   *process
	closed bool
}

type process struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

// FromEnvironment returns nil unless the desktop operator explicitly supplies
// two absolute paths. No paths or configuration come from an MCP request.
func FromEnvironment() *Client {
	python, dir := os.Getenv("WEB_MCP_MODEL_PYTHON"), os.Getenv("WEB_MCP_MODEL_DIR")
	if !filepath.IsAbs(python) || !filepath.IsAbs(dir) {
		return nil
	}
	return &Client{launch: func() *exec.Cmd {
		cmd := exec.Command(python, "-I", "-u", "-c", worker, dir)
		cmd.Dir = dir
		cmd.Env = []string{}
		for _, name := range []string{"SystemRoot", "WINDIR", "PATH", "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL"} {
			if value, ok := os.LookupEnv(name); ok {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
		}
		cmd.Stderr = io.Discard
		return cmd
	}}
}

func (c *Client) start() error {
	cmd := c.launch()
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	c.proc = &process{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 32)}
	return nil
}

func (c *Client) reset() {
	if p := c.proc; p != nil {
		c.proc = nil
		p.in.Close()
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
}

// Review sends a bounded JSON string over an anonymous pipe. It may warn, but a
// false result never means safe or authorized. Requests are serialized.
func (c *Client) Review(ctx context.Context, text string) (bool, error) {
	if len(text) == 0 || len(text) > MaxText {
		return false, errWorker
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed {
		return false, errWorker
	}
	if c.proc == nil {
		if err := c.start(); err != nil {
			return false, errWorker
		}
	}
	p := c.proc
	stop := context.AfterFunc(ctx, func() { _ = p.cmd.Process.Kill() })
	err := json.NewEncoder(p.in).Encode(text)
	var response []byte
	if err == nil {
		response, err = p.out.ReadSlice('\n')
	}
	if !stop() || err != nil || ctx.Err() != nil {
		c.reset()
		return false, errWorker
	}
	switch string(response) {
	case "flag\n":
		return true, nil
	case "none\n":
		return false, nil
	default:
		c.reset()
		return false, errWorker
	}
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.reset()
}
