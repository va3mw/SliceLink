// Package config holds persisted user settings. The SmartLink refresh token is
// not kept here; see the smartlink package.
package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// DefaultPort is the FlexRadio API port that local clients connect to.
const DefaultPort = 4992

// Options are the settings edited together in the Settings dialog.
type Options struct {
	ListenIP   string   `json:"listen_ip"` // empty = pick the LAN address
	Allow      []string `json:"allow"`     // client addresses or CIDR ranges
	LogTraffic bool     `json:"log_traffic"`

	AutoReconnect bool `json:"auto_reconnect"`
}

// MaxPorts is how many client ports can be set up.
const MaxPorts = 8

// Port is one input for a local client: the client connects to this PC's
// address and this port number.
type Port struct {
	Name string `json:"name"`
	Port int    `json:"port"`
}

// ValidatePorts cleans up and checks the whole list.
func ValidatePorts(ports []Port) error {
	if len(ports) > MaxPorts {
		return fmt.Errorf("at most %d client ports", MaxPorts)
	}
	used := map[int]string{}
	for i := range ports {
		p := &ports[i]
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" || len([]rune(p.Name)) > 24 {
			return fmt.Errorf("give the client a name of up to 24 characters")
		}
		if p.Port < 1024 || p.Port > 65535 {
			return fmt.Errorf("port must be 1024-65535")
		}
		if other, ok := used[p.Port]; ok {
			return fmt.Errorf("port %d is already used by %s", p.Port, other)
		}
		used[p.Port] = p.Name
	}
	return nil
}

// Validate cleans up and checks options from the UI.
func (o *Options) Validate() error {
	o.ListenIP = strings.TrimSpace(o.ListenIP)
	if o.ListenIP != "" {
		ip, err := netip.ParseAddr(o.ListenIP)
		if err != nil || !ip.Is4() {
			return fmt.Errorf("listen address %q is not an IPv4 address", o.ListenIP)
		}
		if ip.IsUnspecified() || !(ip.IsPrivate() || ip.IsLoopback()) {
			return fmt.Errorf("listen address must be one private LAN address: client ports have no password")
		}
	}
	allow := []string{}
	for _, a := range o.Allow {
		if a = strings.TrimSpace(a); a == "" || slices.Contains(allow, a) {
			continue
		}
		p, err := ParseAllow(a)
		if err != nil {
			return err
		}
		if p.Bits() < 16 {
			return fmt.Errorf("allowed range %s is too wide (use /16 or smaller)", a)
		}
		allow = append(allow, a)
	}
	o.Allow = allow
	return nil
}

// ParseAllow reads one allow-list entry: an address or a CIDR range.
func ParseAllow(s string) (netip.Prefix, error) {
	if ip, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, fmt.Errorf("allowed client %q is not an address or range", s)
	}
	return p.Masked(), nil
}

type Config struct {
	Enabled     bool              `json:"enabled"`      // gateway on
	RadioSerial string            `json:"radio_serial"` // selected radio
	Email       string            `json:"email"`        // pre-fills the sign-in box
	Pins        map[string]string `json:"pins"`         // radio serial -> certificate SHA-256
	Ports       []Port            `json:"ports"`        // client ports
	Window      *WindowRect       `json:"window,omitempty"`
	Options
}

// WindowRect is the main window's normal position, physical pixels.
type WindowRect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

func Default() *Config {
	return &Config{
		Pins:    map[string]string{},
		Ports:   []Port{{Name: "Client 1", Port: DefaultPort}},
		Options: Options{Allow: []string{}, AutoReconnect: true},
	}
}

func (c Config) clone() Config {
	c.Allow = append([]string{}, c.Allow...)
	c.Pins = maps.Clone(c.Pins)
	c.Ports = append([]Port{}, c.Ports...)
	return c
}

type Store struct {
	mu   sync.Mutex
	path string
	cfg  *Config
}

func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "SliceLink")
}

func Load() *Store { return LoadFrom(filepath.Join(Dir(), "config.json")) }

func LoadFrom(path string) *Store {
	s := &Store{path: path, cfg: Default()}
	if b, err := os.ReadFile(path); err == nil {
		c := Default()
		// A hand-edited file that fails validation must not open the gateway.
		if json.Unmarshal(b, c) == nil && c.Options.Validate() == nil && ValidatePorts(c.Ports) == nil {
			if c.Pins == nil {
				c.Pins = map[string]string{}
			}
			s.cfg = c
		}
	}
	return s
}

// Get returns a copy of the config.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.clone()
}

// Update applies f to the config and saves it. The change takes effect even
// if saving fails; the error says it was not saved.
func (s *Store) Update(f func(c *Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.cfg)
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err == nil {
		err = WriteFile(s.path, b)
	}
	if err != nil {
		return fmt.Errorf("settings not saved: %w", err)
	}
	return nil
}

// WriteFile replaces path in one step, readable only by this user.
func WriteFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
