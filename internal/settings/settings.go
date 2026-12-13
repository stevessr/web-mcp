package settings

import (
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Settings struct {
	Shell        string `json:"shell"`
	Persistent   bool   `json:"persistent"`
	IdleSeconds  int    `json:"idleSeconds,omitempty"`
	Workspace    string `json:"workspace,omitempty"`
	TunnelDomain string `json:"tunnelDomain,omitempty"`
	TunnelConfig string `json:"tunnelConfig,omitempty"`
	TunnelName   string `json:"tunnelName,omitempty"`
	WebPort      int    `json:"webPort,omitempty"`
	WebVNCTarget string `json:"webVNCTarget,omitempty"`
	WebVNCOnly   bool   `json:"webVNCOnly,omitempty"`
}

func Default() Settings {
	if runtime.GOOS == "windows" {
		return Settings{Shell: "pwsh"}
	}
	return Settings{Shell: "sh"}
}

// ValidateWebOptions validates the desktop's saved defaults, not an enablement
// flag: saving connection options must not start a web listener.
func ValidateWebOptions(port int, target string) error {
	if port < 1 || port > 65535 {
		return errors.New("web console port must be between 1 and 65535")
	}
	if target != "" {
		addr, err := netip.ParseAddrPort(target)
		if err != nil || !addr.Addr().Unmap().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
			return errors.New("VNC target must be a numeric loopback address and nonzero port")
		}
	}
	return nil
}

func (s Settings) WebConsolePort() int {
	if s.WebPort == 0 {
		return 8766
	}
	return s.WebPort
}

func (s Settings) Validate() error {
	switch s.Shell {
	case "pwsh", "fish", "bash", "sh":
	default:
		return errors.New("shell must be pwsh, fish, bash or sh")
	}
	if s.IdleSeconds != 0 && (s.IdleSeconds < 30 || s.IdleSeconds > 120) {
		return errors.New("shell idle timeout must be between 30 and 120 seconds")
	}
	for _, value := range []string{s.Workspace, s.TunnelDomain, s.TunnelConfig, s.TunnelName} {
		if len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("connection setting is too long or contains a control character")
		}
	}
	if s.Workspace != "" && !filepath.IsAbs(s.Workspace) {
		return errors.New("workspace must be an absolute path")
	}
	if s.TunnelDomain != "" {
		u, err := url.Parse(s.TunnelDomain)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return errors.New("tunnel address must be an HTTPS origin without credentials")
		}
	}
	return ValidateWebOptions(s.WebConsolePort(), s.WebVNCTarget)
}

func (s Settings) IdleTimeout() time.Duration {
	if s.IdleSeconds == 0 {
		return 120 * time.Second
	}
	return time.Duration(s.IdleSeconds) * time.Second
}

func path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "web-mcp", "settings.json"), nil
}

func Load() (Settings, error) {
	p, err := path()
	if err != nil {
		return Default(), err
	}
	return loadFile(p)
}

const maxSettingsBytes = 16 * 1024

func loadFile(p string) (Settings, error) {
	file, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Default(), err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxSettingsBytes+1))
	if err != nil {
		return Default(), err
	}
	if len(b) > maxSettingsBytes {
		return Default(), errors.New("settings file too large")
	}
	var s Settings
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&s); err != nil {
		return Default(), err
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		return Default(), errors.New("unexpected trailing settings data")
	}
	if err = s.Validate(); err != nil {
		return Default(), err
	}
	return s, nil
}

func Save(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	p, err := path()
	if err != nil {
		return err
	}
	return saveFile(p, s)
}

func saveFile(p string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxSettingsBytes {
		return errors.New("settings file too large")
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}
