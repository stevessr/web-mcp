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

// Fixed error classes, never stderr, paths or request details from the worker.
var (
	ErrNotConfigured = errors.New("offline reviewer environment is unset")
	ErrPythonPath    = errors.New("WEB_MCP_MODEL_PYTHON must be an absolute path")
	ErrModelDir      = errors.New("WEB_MCP_MODEL_DIR must be an absolute path")
	ErrInterpreter   = errors.New("could not launch offline reviewer Python")
	ErrDependencies  = errors.New("offline reviewer Python dependencies unavailable")
	ErrAssetMissing  = errors.New("offline reviewer assets missing")
	ErrAssetInvalid  = errors.New("offline reviewer assets unreadable or incorrect")
	ErrModelLoad     = errors.New("offline reviewer model initialization failed")
	ErrInference     = errors.New("offline reviewer inference failed")
	ErrProtocol      = errors.New("offline reviewer did not respond as expected")
)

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

// FromEnvironment returns a configuration error unless the desktop operator explicitly supplies
// two absolute paths. No paths or configuration come from an MCP request.
func FromEnvironment() (*Client, error) {
	python, dir := os.Getenv("WEB_MCP_MODEL_PYTHON"), os.Getenv("WEB_MCP_MODEL_DIR")
	switch {
	case python == "" && dir == "":
		return nil, ErrNotConfigured
	case !filepath.IsAbs(python):
		return nil, ErrPythonPath
	case !filepath.IsAbs(dir):
		return nil, ErrModelDir
	}
	return &Client{launch: func() *exec.Cmd {
		cmd := exec.Command(python, "-I", "-u", "-c", worker, dir)
		cmd.Dir = filepath.Dir(python)
		cmd.Env = []string{}
		for _, name := range []string{"SystemRoot", "WINDIR", "PATH", "TEMP", "TMP", "TMPDIR", "LANG", "LC_ALL"} {
			if value, ok := os.LookupEnv(name); ok {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
		}
		cmd.Stderr = io.Discard
		return cmd
	}}, nil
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

func startupError(line string) error {
	switch line {
	case "ready/1\n":
		return nil
	case "deps\n":
		return ErrDependencies
	case "asset-missing\n":
		return ErrAssetMissing
	case "asset-invalid\n":
		return ErrAssetInvalid
	case "load-error\n":
		return ErrModelLoad
	default:
		return ErrProtocol
	}
}

// exchange waits for a versioned ready signal before sending any payload.
// A cancelled or broken exchange reaps the process; the next click starts fresh.
func (c *Client) exchange(ctx context.Context, value any) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.closed {
		return "", ErrProtocol
	}
	starting := c.proc == nil
	if starting {
		if err := c.start(); err != nil {
			return "", ErrInterpreter
		}
	}
	p := c.proc
	stop := context.AfterFunc(ctx, func() { _ = p.cmd.Process.Kill() })
	result, err := exchangeFrame(p, starting, value)
	stop()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		c.reset()
		return "", err
	}
	return result, nil
}

func exchangeFrame(p *process, starting bool, value any) (string, error) {
	if starting {
		banner, err := p.out.ReadSlice('\n')
		if err != nil {
			return "", ErrProtocol
		}
		if err := startupError(string(banner)); err != nil {
			return "", err
		}
	}
	if err := json.NewEncoder(p.in).Encode(value); err != nil {
		return "", ErrProtocol
	}
	response, err := p.out.ReadSlice('\n')
	if err != nil {
		return "", ErrProtocol
	}
	switch string(response) {
	case "pong\n":
		if value == nil {
			return "pong", nil
		}
	case "flag\n", "none\n":
		if value != nil {
			return string(response), nil
		}
	case "error\n":
		return "", ErrInference
	}
	return "", ErrProtocol
}

// Probe checks startup and the private pipe without passing any request data.
func (c *Client) Probe(ctx context.Context) error {
	_, err := c.exchange(ctx, nil)
	return err
}

// Review sends a bounded JSON string over an anonymous pipe. A false result
// never means safe or authorized.
func (c *Client) Review(ctx context.Context, text string) (bool, error) {
	if len(text) == 0 || len(text) > MaxText {
		return false, ErrProtocol
	}
	result, err := c.exchange(ctx, text)
	return result == "flag\n", err
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.reset()
}
