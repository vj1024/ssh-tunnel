// Package engine implements the SSH tunnel core: configuration, connection
// supervision (keepalive and automatic reconnect) and local port forwarding.
//
// The engine is transport agnostic. Shells (desktop, Android, headless) drive
// it through Call and subscribe to State, Log and Config events.
package engine

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"strconv"
	"time"
)

// ConfigVersion is the schema version stored alongside the configuration.
const ConfigVersion = 1

// TunnelType selects how a tunnel picks the destination of each connection.
type TunnelType string

const (
	// TunnelLocal forwards a local port to a fixed destination reachable from the server.
	TunnelLocal TunnelType = "local"
	// TunnelSocks5 exposes a SOCKS5 proxy on a local port; the destination is chosen per connection.
	TunnelSocks5 TunnelType = "socks5"
)

// AuthType selects how the server authenticates.
type AuthType string

const (
	AuthPassword AuthType = "password"
	AuthKey      AuthType = "key"
)

const (
	DefaultKeepAliveIntervalSec = 20
	DefaultKeepAliveTimeoutSec  = 5
	DefaultKeepAliveMaxMissed   = 3
	DefaultListenAddr           = "127.0.0.1"
	DefaultDestHost             = "127.0.0.1"
	DefaultSSHPort              = 22
)

// KeepAlive is the application level keepalive. Every IntervalSec seconds a
// request is sent and must be answered within TimeoutSec. MaxMissed
// consecutive misses mean the connection is dead and it is re-established.
type KeepAlive struct {
	IntervalSec int `json:"intervalSec"`
	TimeoutSec  int `json:"timeoutSec"`
	MaxMissed   int `json:"maxMissed"`
}

func (k KeepAlive) interval() time.Duration { return time.Duration(k.IntervalSec) * time.Second }
func (k KeepAlive) timeout() time.Duration  { return time.Duration(k.TimeoutSec) * time.Second }

// Tunnel is one local listener owned by a server.
type Tunnel struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       TunnelType `json:"type"`
	ListenAddr string     `json:"listenAddr"`
	ListenPort int        `json:"listenPort"`
	// DestHost and DestPort are the target of a local forward, resolved from
	// the server side. Ignored for SOCKS5.
	DestHost string `json:"destHost,omitempty"`
	DestPort int    `json:"destPort,omitempty"`
	// Enabled is the desired state. Enabled tunnels are (re)connected
	// automatically, including when the engine starts.
	Enabled bool `json:"enabled"`
}

// ListenAddress is the address the tunnel listens on.
func (t *Tunnel) ListenAddress() string {
	return net.JoinHostPort(t.ListenAddr, strconv.Itoa(t.ListenPort))
}

// DestAddress is the target of a local forward.
func (t *Tunnel) DestAddress() string {
	return net.JoinHostPort(t.DestHost, strconv.Itoa(t.DestPort))
}

// DisplayName returns the configured name or a generated one.
func (t *Tunnel) DisplayName() string {
	if t.Name != "" {
		return t.Name
	}
	if t.Type == TunnelSocks5 {
		return "SOCKS5 " + t.ListenAddress()
	}
	return t.ListenAddress() + " → " + t.DestAddress()
}

// Server is an SSH host plus the tunnels that share its session.
type Server struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	User     string   `json:"user"`
	AuthType AuthType `json:"authType"`
	// Password, PrivateKey and KeyPassphrase are secrets. The configuration is
	// only persisted through a BlobStore that protects it at rest.
	Password      string `json:"password,omitempty"`
	PrivateKey    string `json:"privateKey,omitempty"`
	KeyPassphrase string `json:"keyPassphrase,omitempty"`
	// HostKey is the pinned host key fingerprint ("SHA256:…"), set after the
	// user confirmed it on first connect. Empty means never confirmed.
	HostKey string `json:"hostKey,omitempty"`
	// KeyType is the algorithm of the pinned host key (e.g. "ssh-ed25519").
	KeyType   string    `json:"keyType,omitempty"`
	KeepAlive KeepAlive `json:"keepAlive"`
	Tunnels   []Tunnel  `json:"tunnels"`
}

// Address is the SSH endpoint.
func (s *Server) Address() string {
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

func (s *Server) Clone() Server {
	c := *s
	c.Tunnels = append([]Tunnel(nil), s.Tunnels...)
	return c
}

// FindTunnel returns a copy of the tunnel with the given ID.
func (s *Server) FindTunnel(id string) (Tunnel, bool) {
	for _, t := range s.Tunnels {
		if t.ID == id {
			return t, true
		}
	}
	return Tunnel{}, false
}

// Settings are engine-wide preferences. Shell specific options live in
// Platform so every shell can store its own without schema changes.
type Settings struct {
	// AutoConnect starts all enabled tunnels when the engine starts.
	AutoConnect bool           `json:"autoConnect"`
	Lang        string         `json:"lang"`  // "zh" or "en"
	Theme       string         `json:"theme"` // "system", "light" or "dark"
	Platform    map[string]any `json:"platform"`
}

// Config is everything that is persisted.
type Config struct {
	Version  int      `json:"version"`
	Servers  []Server `json:"servers"`
	Settings Settings `json:"settings"`
}

// DefaultConfig is used when nothing has been stored yet.
func DefaultConfig() Config {
	return Config{
		Version:  ConfigVersion,
		Servers:  []Server{},
		Settings: Settings{AutoConnect: true, Lang: "zh", Theme: "system", Platform: map[string]any{}},
	}
}

// Clone returns a deep copy.
func (c *Config) Clone() Config {
	n := *c
	n.Servers = make([]Server, len(c.Servers))
	for i := range c.Servers {
		n.Servers[i] = c.Servers[i].Clone()
	}
	if c.Settings.Platform != nil {
		n.Settings.Platform = make(map[string]any, len(c.Settings.Platform))
		for k, v := range c.Settings.Platform {
			n.Settings.Platform[k] = v
		}
	}
	return n
}

// FindServer returns a copy of the server with the given ID.
func (c *Config) FindServer(id string) (Server, int, bool) {
	for i := range c.Servers {
		if c.Servers[i].ID == id {
			return c.Servers[i].Clone(), i, true
		}
	}
	return Server{}, -1, false
}

// FindTunnel locates a tunnel and its owning server.
func (c *Config) FindTunnel(id string) (Server, Tunnel, int, int, bool) {
	for i := range c.Servers {
		for j := range c.Servers[i].Tunnels {
			if c.Servers[i].Tunnels[j].ID == id {
				return c.Servers[i].Clone(), c.Servers[i].Tunnels[j], i, j, true
			}
		}
	}
	return Server{}, Tunnel{}, -1, -1, false
}

// Normalize fills defaults and missing IDs. Call it before Validate.
func (c *Config) Normalize() {
	if c.Version == 0 {
		c.Version = ConfigVersion
	}
	if c.Servers == nil {
		c.Servers = []Server{}
	}
	if c.Settings.Platform == nil {
		c.Settings.Platform = map[string]any{}
	}
	if c.Settings.Lang == "" {
		c.Settings.Lang = "zh"
	}
	if c.Settings.Theme == "" {
		c.Settings.Theme = "system"
	}
	for i := range c.Servers {
		s := &c.Servers[i]
		if s.ID == "" {
			s.ID = newID()
		}
		if s.Port == 0 {
			s.Port = DefaultSSHPort
		}
		if s.AuthType == "" {
			s.AuthType = AuthPassword
		}
		if s.KeepAlive.IntervalSec == 0 {
			s.KeepAlive.IntervalSec = DefaultKeepAliveIntervalSec
		}
		if s.KeepAlive.TimeoutSec == 0 {
			s.KeepAlive.TimeoutSec = DefaultKeepAliveTimeoutSec
		}
		if s.KeepAlive.MaxMissed == 0 {
			s.KeepAlive.MaxMissed = DefaultKeepAliveMaxMissed
		}
		s.KeepAlive.IntervalSec = clamp(s.KeepAlive.IntervalSec, 1, 3600)
		s.KeepAlive.TimeoutSec = clamp(s.KeepAlive.TimeoutSec, 1, 60)
		s.KeepAlive.MaxMissed = clamp(s.KeepAlive.MaxMissed, 1, 10)
		if s.Tunnels == nil {
			s.Tunnels = []Tunnel{}
		}
		for j := range s.Tunnels {
			t := &s.Tunnels[j]
			if t.ID == "" {
				t.ID = newID()
			}
			if t.Type == "" {
				t.Type = TunnelLocal
			}
			if t.ListenAddr == "" {
				t.ListenAddr = DefaultListenAddr
			}
			if t.Type == TunnelSocks5 {
				t.DestHost, t.DestPort = "", 0
			} else if t.DestHost == "" {
				t.DestHost = DefaultDestHost
			}
		}
	}
}

// Validate checks the configuration. Call Normalize first.
func (c *Config) Validate() error {
	ids := map[string]bool{}
	for i := range c.Servers {
		s := &c.Servers[i]
		if ids[s.ID] {
			return invalidf("服务器 ID 重复")
		}
		ids[s.ID] = true
		if err := validateServer(s); err != nil {
			return err
		}
		for j := range s.Tunnels {
			if err := validateTunnel(&s.Tunnels[j]); err != nil {
				return err
			}
		}
	}
	return c.validateListenPorts()
}

func validateServer(s *Server) error {
	if s.Host == "" {
		return invalidf("服务器地址不能为空")
	}
	if s.Port < 1 || s.Port > 65535 {
		return invalidf("SSH 端口必须在 1–65535 之间")
	}
	if s.User == "" {
		return invalidf("用户名不能为空")
	}
	switch s.AuthType {
	case AuthPassword:
		if s.Password == "" {
			return invalidf("密码不能为空")
		}
	case AuthKey:
		if s.PrivateKey == "" {
			return invalidf("私钥不能为空")
		}
	default:
		return invalidf("未知的认证方式")
	}
	return nil
}

func validateTunnel(t *Tunnel) error {
	if t.ListenPort < 1 || t.ListenPort > 65535 {
		return invalidf("本地端口必须在 1–65535 之间")
	}
	if net.ParseIP(t.ListenAddr) == nil {
		return invalidf("监听地址 %q 不是合法的 IP", t.ListenAddr)
	}
	switch t.Type {
	case TunnelLocal:
		if t.DestHost == "" {
			return invalidf("目标地址不能为空")
		}
		if t.DestPort < 1 || t.DestPort > 65535 {
			return invalidf("目标端口必须在 1–65535 之间")
		}
	case TunnelSocks5:
	default:
		return invalidf("未知的隧道类型")
	}
	return nil
}

// validateListenPorts rejects tunnels that would fight over the same port.
// Two different specific addresses may share a port, but a wildcard listener
// conflicts with everything on its port.
func (c *Config) validateListenPorts() error {
	exact := map[string]string{}    // "addr:port" → tunnel name
	wildcard := map[string]string{} // "port" → name of a wildcard listener
	any := map[string]string{}      // "port" → name of any listener
	for _, s := range c.Servers {
		for _, t := range s.Tunnels {
			name := t.DisplayName()
			conflict := func(other string) error {
				return invalidf("本地端口 %d 已被隧道「%s」使用", t.ListenPort, other)
			}
			if other, ok := exact[t.ListenAddress()]; ok {
				return conflict(other)
			}
			port := strconv.Itoa(t.ListenPort)
			if net.ParseIP(t.ListenAddr).IsUnspecified() {
				if other, ok := any[port]; ok {
					return conflict(other)
				}
				wildcard[port] = name
			} else if other, ok := wildcard[port]; ok {
				return conflict(other)
			}
			exact[t.ListenAddress()] = name
			if _, ok := any[port]; !ok {
				any[port] = name
			}
		}
	}
	return nil
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
