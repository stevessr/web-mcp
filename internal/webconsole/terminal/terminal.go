// Package terminal keeps explicitly created local shell sessions alive between
// authenticated browser connections. Authentication belongs to the parent mux.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	pongTimeout  = 45 * time.Second
	maxSessions  = 8
	maxClients   = 8
	scrollback   = 128 << 10
	readChunk    = 8 << 10
	maxInput     = 4096
	writeTimeout = 5 * time.Second
	detachedTTL  = 30 * time.Minute
	sessionTTL   = 8 * time.Hour
)

type Config struct {
	Workspace string
	Shell     string
	// CheckOrigin can vouch for an exact Origin already checked by the
	// root mux; nil uses gorilla's default same-host policy.
	CheckOrigin func(*http.Request) bool
}

type Handler struct {
	mu               sync.Mutex
	workspace, shell string
	args             []string
	checkOrigin      func(*http.Request) bool
	sessions         map[string]*session
	closed           bool
	done             chan struct{}
	wg               sync.WaitGroup
}

// New validates an explicitly configured local shell and working directory.
// The working directory is a starting directory, not an OS sandbox.
func New(c Config) (*Handler, error) {
	if !supported {
		return nil, errors.New("web terminal PTY unavailable on this platform")
	}
	if c.Workspace == "" {
		return nil, errors.New("terminal workspace is required")
	}
	workspace, err := filepath.Abs(c.Workspace)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return nil, errors.New("terminal workspace is not a directory")
	}
	var args []string
	switch c.Shell {
	case "bash", "fish", "sh":
		args = []string{"-i"}
	case "pwsh":
		args = []string{"-NoLogo", "-NoProfile"}
	default:
		return nil, errors.New("unsupported terminal shell")
	}
	shell, err := exec.LookPath(c.Shell)
	if err != nil {
		return nil, errors.New("configured terminal shell unavailable")
	}
	h := &Handler{workspace: workspace, shell: shell, args: args, checkOrigin: c.CheckOrigin, sessions: make(map[string]*session), done: make(chan struct{})}
	h.startWorker(h.reap)
	return h, nil
}

type Summary struct {
	ID                 string    `json:"id"`
	CreatedAt          time.Time `json:"createdAt"`
	Clients            int       `json:"clients"`
	ControllerAttached bool      `json:"controllerAttached"`
	Exited             bool      `json:"exited"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	parts := strings.Split(r.URL.Path, "/")
	if r.URL.Path == "/sessions" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, struct {
				Sessions []Summary `json:"sessions"`
			}{h.list()})
		case http.MethodPost:
			if r.ContentLength != 0 {
				http.Error(w, "unexpected request body", http.StatusBadRequest)
				return
			}
			s, status := h.create()
			if s == nil {
				http.Error(w, http.StatusText(status), status)
				return
			}
			writeJSON(w, http.StatusCreated, s.summary())
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}
	if len(parts) < 3 || len(parts) > 4 || parts[0] != "" || parts[1] != "sessions" || !validID(parts[2]) {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	s := h.sessions[parts[2]]
	h.mu.Unlock()
	if s == nil {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 3 && r.Method == http.MethodDelete {
		h.remove(s.id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(parts) == 4 && parts[3] == "ws" && r.Method == http.MethodGet {
		s.serveWS(w, r, h.checkOrigin, pongTimeout)
		return
	}
	http.NotFound(w, r)
}

func validID(id string) bool {
	return len(id) == 32 && strings.IndexFunc(id, func(r rune) bool { return !(r >= 'a' && r <= 'f' || r >= '0' && r <= '9') }) == -1
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (h *Handler) list() []Summary {
	h.mu.Lock()
	defer h.mu.Unlock()
	all := make([]Summary, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s.summary())
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.Before(all[j].CreatedAt) })
	return all
}

func (h *Handler) create() (*session, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, http.StatusServiceUnavailable
	}
	if len(h.sessions) >= maxSessions {
		return nil, http.StatusTooManyRequests
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, http.StatusInternalServerError
	}
	id := hex.EncodeToString(raw[:])
	if h.sessions[id] != nil {
		return nil, http.StatusInternalServerError
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, h.shell, h.args...)
	cmd.Dir = h.workspace
	for _, key := range []string{"HOME", "PATH", "LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color", "COLORTERM=truecolor", "SHELL="+h.shell)
	console, err := start(cmd)
	if err != nil {
		cancel()
		return nil, http.StatusServiceUnavailable
	}
	s := &session{id: id, createdAt: now, detachedAt: now, console: console, cancel: cancel, done: make(chan struct{}), input: make(chan inputEvent, 16), clients: make(map[uint64]*client)}
	h.sessions[id] = s
	h.startWorker(func() { _ = cmd.Wait() })
	h.startWorker(s.readConsole)
	h.startWorker(s.writeConsole)
	return s, http.StatusCreated
}

func (h *Handler) remove(id string) {
	h.mu.Lock()
	s := h.sessions[id]
	delete(h.sessions, id)
	h.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (h *Handler) reap() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-h.done:
			return
		case now := <-tick.C:
			h.mu.Lock()
			var expired []*session
			for id, s := range h.sessions {
				s.mu.Lock()
				if now.Sub(s.createdAt) >= sessionTTL || (len(s.clients) == 0 && now.Sub(s.detachedAt) >= detachedTTL) {
					delete(h.sessions, id)
					expired = append(expired, s)
				}
				s.mu.Unlock()
			}
			h.mu.Unlock()
			for _, s := range expired {
				s.close()
			}
		}
	}
}

func (h *Handler) startWorker(worker func()) {
	h.wg.Add(1)
	go func() { defer h.wg.Done(); worker() }()
}

func (h *Handler) Close() error {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		close(h.done)
		for _, s := range h.sessions {
			s.close()
		}
		clear(h.sessions)
	}
	h.mu.Unlock()
	h.wg.Wait()
	return nil
}

type session struct {
	mu                    sync.Mutex
	id                    string
	createdAt, detachedAt time.Time
	console               *os.File
	cancel                context.CancelFunc
	done                  chan struct{}
	stopOnce              sync.Once
	exited                bool
	transcript            []byte
	clients               map[uint64]*client
	next, controller      uint64
	input                 chan inputEvent
}

type client struct {
	out  chan frame
	done chan struct{}
	once sync.Once
}

func (c *client) stop() { c.once.Do(func() { close(c.done) }) }

type inputEvent struct {
	client     uint64
	bytes      []byte
	cols, rows uint16
}
type frame struct {
	binary []byte
	text   string
}

var exitFrame = frame{text: `{"type":"exit"}`}

func role(writable bool) frame {
	if writable {
		return frame{text: `{"type":"role","writable":true}`}
	}
	return frame{text: `{"type":"role","writable":false}`}
}

func (s *session) summary() Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Summary{s.id, s.createdAt, len(s.clients), s.controller != 0 && !s.exited, s.exited}
}
func (s *session) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}
func (s *session) close() {
	s.stopOnce.Do(func() {
		close(s.done)
		s.cancel()
		_ = s.console.Close()
	})
}

func (s *session) send(c *client, f frame) {
	select {
	case <-c.done:
	case c.out <- f:
	default:
		c.stop() // A stalled observer must not block the PTY or other observers.
	}
}
func (s *session) attach() (*client, uint64, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() || len(s.clients) >= maxClients {
		return nil, 0, nil
	}
	s.next++
	id := s.next
	c := &client{out: make(chan frame, 32), done: make(chan struct{})}
	s.clients[id] = c
	if s.controller == 0 && !s.exited {
		s.controller = id
	}
	s.send(c, role(s.controller == id && !s.exited))
	if s.exited {
		s.send(c, exitFrame)
	}
	return c, id, append([]byte(nil), s.transcript...)
}
func (s *session) detach(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, id)
	if len(s.clients) == 0 {
		s.detachedAt = time.Now()
	}
	if s.controller != id {
		return
	}
	s.controller = 0
	if s.exited {
		return
	}
	for candidate := range s.clients {
		if s.controller == 0 || candidate < s.controller {
			s.controller = candidate
		}
	}
	if s.controller != 0 {
		s.send(s.clients[s.controller], role(true))
	}
}

func (s *session) readConsole() {
	b := make([]byte, readChunk)
	for {
		n, err := s.console.Read(b)
		if n > 0 {
			data := append([]byte(nil), b[:n]...)
			s.mu.Lock()
			if extra := len(s.transcript) + n - scrollback; extra > 0 {
				copy(s.transcript, s.transcript[extra:])
				s.transcript = s.transcript[:len(s.transcript)-extra]
			}
			s.transcript = append(s.transcript, data...)
			for _, c := range s.clients {
				s.send(c, frame{binary: data})
			}
			s.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	_ = s.console.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exited = true
	s.controller = 0
	s.detachedAt = time.Now()
	for _, c := range s.clients {
		s.send(c, role(false))
		s.send(c, exitFrame)
	}
}

func (s *session) writeConsole() {
	for {
		select {
		case <-s.done:
			return
		case item := <-s.input:
			s.mu.Lock()
			permitted := item.client == s.controller && !s.exited
			s.mu.Unlock()
			if !permitted {
				continue
			}
			if len(item.bytes) > 0 {
				_ = s.console.SetWriteDeadline(time.Now().Add(time.Second))
				_, _ = s.console.Write(item.bytes)
			} else {
				_ = resize(s.console, item.cols, item.rows)
			}
		}
	}
}

var browserUpgrade = websocket.Upgrader{
	Subprotocols:     []string{"webmcp-terminal"},
	HandshakeTimeout: 5 * time.Second,
	ReadBufferSize:   4096,
	WriteBufferSize:  8192,
}

func (s *session) serveWS(w http.ResponseWriter, r *http.Request, checkOrigin func(*http.Request) bool, timeout time.Duration) {
	upgrade := browserUpgrade
	upgrade.CheckOrigin = checkOrigin
	conn, err := upgrade.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// A browser disappearing without a close frame must not hold the writer
	// slot until the PTY expires. Browsers answer control frames automatically.
	stop := context.AfterFunc(r.Context(), func() { _ = conn.Close() })
	defer stop()
	if conn.SetReadDeadline(time.Now().Add(timeout)) != nil {
		return
	}
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(timeout)) })
	ping := time.NewTicker(timeout / 2)
	defer ping.Stop()
	conn.SetReadLimit(maxInput)
	c, id, replay := s.attach()
	if c == nil {
		_ = writeBrowser(conn, frame{text: `{"type":"error","message":"terminal is full or closed"}`})
		return
	}
	defer s.detach(id)
	readerDone := make(chan struct{})
	go func() { defer close(readerDone); s.readBrowser(conn, c, id) }()
	defer func() { c.stop(); _ = conn.Close(); <-readerDone }()
	select {
	case f := <-c.out:
		if writeBrowser(conn, f) != nil {
			return
		}
	case <-c.done:
		return
	case <-s.done:
		return
	}
	for len(replay) > 0 {
		select {
		case <-c.done:
			return
		case <-s.done:
			return
		default:
		}
		n := min(len(replay), readChunk)
		if writeBrowser(conn, frame{binary: replay[:n]}) != nil {
			return
		}
		replay = replay[n:]
	}
	for {
		select {
		case <-c.done:
			return
		case <-s.done:
			return
		case <-ping.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
				return
			}
		case f := <-c.out:
			if writeBrowser(conn, f) != nil {
				return
			}
		}
	}
}

func writeBrowser(conn *websocket.Conn, f frame) error {
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if f.binary != nil {
		return conn.WriteMessage(websocket.BinaryMessage, f.binary)
	}
	return conn.WriteMessage(websocket.TextMessage, []byte(f.text))
}

func (s *session) readBrowser(conn *websocket.Conn, c *client, id uint64) {
	defer c.stop()
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil || len(data) == 0 {
			return
		}
		s.mu.Lock()
		permitted := s.controller == id && !s.exited
		s.mu.Unlock()
		if !permitted {
			continue
		}
		event := inputEvent{client: id}
		if kind == websocket.BinaryMessage {
			event.bytes = data
		} else {
			var request struct {
				Type string `json:"type"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			d := json.NewDecoder(strings.NewReader(string(data)))
			d.DisallowUnknownFields()
			var extra any
			if d.Decode(&request) != nil || d.Decode(&extra) != io.EOF || request.Type != "resize" || request.Cols < 1 || request.Cols > 500 || request.Rows < 1 || request.Rows > 500 {
				return
			}
			event.cols = request.Cols
			event.rows = request.Rows
		}
		select {
		case <-s.done:
			return
		case <-c.done:
			return
		case s.input <- event:
		default:
			return
		}
	}
}
