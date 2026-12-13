package webconsole

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed assets/*
var assets embed.FS

const (
	ticketPrefix   = "webmcp-ticket."
	ticketTTL      = 30 * time.Second
	maxTickets     = 128
	api            = "/console/api"
	terminalPrefix = api + "/terminal"
	vncEndpoint    = api + "/vnc/ws"
)

var sessionPath = regexp.MustCompile("^/sessions/[A-Za-z0-9_-]{1,96}(/ws)?$")

type Config struct {
	Token      string
	ListenAddr string
	// PublicOrigin is an explicitly enabled HTTPS reverse-proxy origin. The
	// managed MCP tunnel is never configured to forward the console port.
	PublicOrigin string
	Terminal     http.Handler
	VNC          http.Handler
	VNCAssets    http.Handler
}

type grant struct {
	host    string
	path    string
	origin  string
	expires time.Time
}

type console struct {
	cfg            Config
	secret         [sha256.Size]byte
	allowedHosts   map[string]bool
	allowedOrigins map[string]bool
	wsSources      []string
	mu             sync.Mutex
	tickets        map[[sha256.Size]byte]grant
	now            func() time.Time
}

func loopbackAuthority(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func validateHTTPSOrigin(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!regexp.MustCompile("^[A-Za-z0-9.:-]+$").MatchString(u.Host) {
		return nil, &url.Error{Op: "validate", URL: "public console origin", Err: errInvalidOrigin{}}
	}
	return u, nil
}

type errInvalidOrigin struct{}

func (errInvalidOrigin) Error() string { return "use an exact HTTPS origin, without a trailing slash" }

func New(cfg Config) (http.Handler, error) {
	if !loopbackAuthority(cfg.ListenAddr) || len(cfg.Token) < 32 {
		return nil, &url.Error{Op: "start", URL: "web console", Err: errInvalidConfig{}}
	}
	c := &console{
		cfg: cfg, secret: sha256.Sum256([]byte("Bearer " + cfg.Token)),
		allowedHosts:   map[string]bool{cfg.ListenAddr: true},
		allowedOrigins: map[string]bool{"http://" + cfg.ListenAddr: true},
		wsSources:      []string{"ws://" + cfg.ListenAddr},
		tickets:        make(map[[sha256.Size]byte]grant), now: time.Now,
	}
	// Don't keep a second plaintext copy of the credential.
	c.cfg.Token = ""
	if cfg.PublicOrigin != "" {
		u, err := validateHTTPSOrigin(cfg.PublicOrigin)
		if err != nil {
			return nil, err
		}
		c.allowedHosts[u.Host] = true
		c.allowedOrigins[u.String()] = true
		c.wsSources = append(c.wsSources, "wss://"+u.Host)
	}
	return c, nil
}

type errInvalidConfig struct{}

func (errInvalidConfig) Error() string {
	return "a loopback listen address and the shared MCP token are required"
}

func (c *console) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Context().Err() != nil {
		http.Error(w, "console stopped", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; worker-src 'self' blob:; connect-src 'self' "+strings.Join(c.wsSources, " ")+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	if !c.allowedHosts[r.Host] || len(r.Header.Values("Origin")) > 1 ||
		(r.Header.Get("Origin") != "" && !c.allowedOrigins[r.Header.Get("Origin")]) ||
		(r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" && r.Header.Get("Sec-Fetch-Site") != "none") {
		http.Error(w, "origin denied", http.StatusForbidden)
		return
	}
	if r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.NotFound(w, r)
		return
	}
	p := r.URL.Path
	switch {
	case p == "/console" || p == "/console/":
		c.serveAsset(w, r, "index.html", "text/html; charset=utf-8")
	case p == "/console/app.js":
		c.serveAsset(w, r, "app.js", "text/javascript; charset=utf-8")
	case p == "/console/app.css":
		c.serveAsset(w, r, "app.css", "text/css; charset=utf-8")
	case p == "/console/assets/xterm.js":
		c.serveAsset(w, r, "xterm.js", "text/javascript; charset=utf-8")
	case p == "/console/assets/xterm-fit.js":
		c.serveAsset(w, r, "xterm-fit.js", "text/javascript; charset=utf-8")
	case p == "/console/assets/xterm.css":
		c.serveAsset(w, r, "xterm.css", "text/css; charset=utf-8")
	case strings.HasPrefix(p, "/console/assets/vnc/") && c.cfg.VNCAssets != nil:
		if method(w, r, http.MethodGet) {
			http.StripPrefix("/console/assets/vnc", c.cfg.VNCAssets).ServeHTTP(w, r)
		}
	case p == api+"/capabilities":
		if method(w, r, http.MethodGet) && c.authorize(w, r, false) {
			writeJSON(w, map[string]bool{"vnc": c.cfg.VNC != nil, "terminal": c.cfg.Terminal != nil})
		}
	case p == api+"/grant":
		if method(w, r, http.MethodPost) && c.authorize(w, r, true) {
			c.issue(w, r)
		}
	case c.websocketPath(p):
		c.connect(w, r)
	case c.cfg.Terminal != nil && strings.HasPrefix(p, terminalPrefix+"/"):
		suffix := strings.TrimPrefix(p, terminalPrefix)
		if (suffix == "/sessions" && (r.Method == http.MethodGet || r.Method == http.MethodPost)) ||
			(sessionPath.MatchString(suffix) && !strings.HasSuffix(suffix, "/ws") && r.Method == http.MethodDelete) {
			if c.authorize(w, r, r.Method != http.MethodGet) {
				r = r.Clone(r.Context())
				r.Header.Del("Authorization")
				r.Body = http.MaxBytesReader(w, r.Body, 1024)
				http.StripPrefix(terminalPrefix, c.cfg.Terminal).ServeHTTP(w, r)
			}
		} else {
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func method(w http.ResponseWriter, r *http.Request, m string) bool {
	if r.Method == m {
		return true
	}
	w.Header().Set("Allow", m)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

func (c *console) serveAsset(w http.ResponseWriter, r *http.Request, n, typ string) {
	if !method(w, r, http.MethodGet) {
		return
	}
	b, err := assets.ReadFile("assets/" + n)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	_, _ = w.Write(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (c *console) authorize(w http.ResponseWriter, r *http.Request, mutating bool) bool {
	if mutating && !c.allowedOrigins[r.Header.Get("Origin")] {
		http.Error(w, "origin required", http.StatusForbidden)
		return false
	}
	a := r.Header.Values("Authorization")
	if len(a) == 1 {
		current := sha256.Sum256([]byte(a[0]))
		if subtle.ConstantTimeCompare(current[:], c.secret[:]) == 1 {
			return true
		}
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
	return false
}

func (c *console) websocketPath(p string) bool {
	if p == vncEndpoint {
		return c.cfg.VNC != nil
	}
	rel := strings.TrimPrefix(p, terminalPrefix)
	return c.cfg.Terminal != nil && rel != p && sessionPath.MatchString(rel) && strings.HasSuffix(rel, "/ws")
}

func (c *console) issue(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || !c.websocketPath(body.Path) {
		http.Error(w, "invalid connection path", http.StatusBadRequest)
		return
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		http.Error(w, "could not issue connection grant", http.StatusInternalServerError)
		return
	}
	ticket := base64.RawURLEncoding.EncodeToString(b[:])
	now := c.now()
	c.mu.Lock()
	for k, g := range c.tickets {
		if !now.Before(g.expires) {
			delete(c.tickets, k)
		}
	}
	if len(c.tickets) >= maxTickets {
		c.mu.Unlock()
		http.Error(w, "too many outstanding connection grants", http.StatusTooManyRequests)
		return
	}
	c.tickets[sha256.Sum256(b[:])] = grant{host: r.Host, path: body.Path, origin: r.Header.Get("Origin"), expires: now.Add(ticketTTL)}
	c.mu.Unlock()
	writeJSON(w, struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expiresIn"`
	}{ticket, int(ticketTTL / time.Second)})
}

func (c *console) connect(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodGet) {
		return
	}
	origin := r.Header.Get("Origin")
	if !c.allowedOrigins[origin] {
		http.Error(w, "origin required", http.StatusForbidden)
		return
	}
	key, keyErr := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
	if len(r.Header.Values("Sec-WebSocket-Key")) != 1 || len(r.Header.Values("Sec-WebSocket-Version")) != 1 || len(r.Header.Values("Upgrade")) != 1 ||
		!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !hasHeaderToken(r.Header.Values("Connection"), "upgrade") ||
		r.Header.Get("Sec-WebSocket-Version") != "13" || keyErr != nil || len(key) != 16 {
		http.Error(w, "WebSocket upgrade required", http.StatusBadRequest)
		return
	}
	var ticket string
	var protocols []string
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, v := range strings.Split(line, ",") {
			v = strings.TrimSpace(v)
			if strings.HasPrefix(v, ticketPrefix) {
				if ticket != "" {
					http.Error(w, "ambiguous connection grant", http.StatusUnauthorized)
					return
				}
				ticket = strings.TrimPrefix(v, ticketPrefix)
				if ticket == "" {
					http.Error(w, "invalid connection grant", http.StatusUnauthorized)
					return
				}
			} else if len(protocols) == 0 && ((v == "binary" && r.URL.Path == vncEndpoint) || (v == "webmcp-terminal" && r.URL.Path != vncEndpoint)) {
				protocols = append(protocols, v)
			} else {
				http.Error(w, "unsupported WebSocket protocol", http.StatusBadRequest)
				return
			}
		}
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(ticket)
	if err != nil || len(raw) != 32 || len(protocols) != 1 || !c.redeem(sha256.Sum256(raw), r.URL.Path, origin, r.Host) {
		http.Error(w, "invalid or expired connection grant", http.StatusUnauthorized)
		return
	}
	// Never pass the ticket to the relay's response or downstream headers.
	r = r.Clone(r.Context())
	r.Header.Del("Sec-WebSocket-Protocol")
	r.Header.Del("Authorization")
	if len(protocols) > 0 {
		r.Header.Set("Sec-WebSocket-Protocol", strings.Join(protocols, ", "))
	}
	if r.URL.Path == vncEndpoint {
		c.cfg.VNC.ServeHTTP(w, r)
		return
	}
	http.StripPrefix(terminalPrefix, c.cfg.Terminal).ServeHTTP(w, r)
}

func (c *console) redeem(hash [sha256.Size]byte, path, origin, host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	g, ok := c.tickets[hash]
	if !ok {
		return false
	}
	if !c.now().Before(g.expires) {
		delete(c.tickets, hash)
		return false
	}
	if g.path != path || g.origin != origin || g.host != host {
		return false
	}
	delete(c.tickets, hash)
	return true
}

func hasHeaderToken(lines []string, token string) bool {
	for _, line := range lines {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}
