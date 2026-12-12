// Package network manages crawler egress. It is deliberately independent of storage.
package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"sync"
	"time"
)

type Config struct {
	Routes     map[string]string          `yaml:"routes"`
	Transports map[string]TransportConfig `yaml:"transports"`
}

type TransportConfig struct {
	Type       string   `yaml:"type"`
	URL        string   `yaml:"url"`
	Username   string   `yaml:"username"`
	Password   string   `yaml:"password"`
	RemoteDNS  *bool    `yaml:"remote_dns"`
	ConfigFile string   `yaml:"config_file"`
	DNS        []string `yaml:"dns"`
	MTU        int      `yaml:"mtu"`
	Hostname   string   `yaml:"hostname"`
	StateDir   string   `yaml:"state_dir"`
	ExitNode   string   `yaml:"exit_node"`
	AuthKey    string   `yaml:"auth_key"`
	ControlURL string   `yaml:"control_url"`
	TimeoutMS  int      `yaml:"timeout_ms"`
}

func (c TransportConfig) timeout() time.Duration {
	if c.TimeoutMS > 0 {
		return time.Duration(c.TimeoutMS) * time.Millisecond
	}
	return 15 * time.Second
}

type Transport interface {
	DialContext(context.Context, string, string) (net.Conn, error)
	ListenPacket(context.Context, string, string) (net.PacketConn, error)
	LookupIP(context.Context, string) ([]netip.Addr, error)
}

type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	cfg    Config
	mu     sync.Mutex
	active map[string]Transport
}

var validName = regexp.MustCompile("^[a-z][a-z0-9_-]*$")

func Validate(cfg Config) error {
	for key, c := range cfg.Transports {
		if !validName.MatchString(key) {
			return fmt.Errorf("invalid transport name %q", key)
		}
		if key == "direct" && c.Type != "direct" {
			return errors.New("direct is reserved for the direct transport")
		}
		if c.TimeoutMS < 0 || c.TimeoutMS > 3_600_000 {
			return fmt.Errorf("transport %s: invalid timeout_ms", key)
		}
		if _, err := dnsServers(c.DNS); err != nil {
			return fmt.Errorf("transport %s: %w", key, err)
		}
		switch c.Type {
		case "direct":
		case "http", "socks5":
			if _, err := newProxy(c); err != nil {
				return fmt.Errorf("transport %s: %w", key, err)
			}
		case "wireguard":
			if c.ConfigFile == "" {
				return fmt.Errorf("transport %s: wireguard requires config_file", key)
			}
			if c.MTU != 0 && (c.MTU < 576 || c.MTU > 65535) {
				return fmt.Errorf("transport %s: invalid mtu", key)
			}
		case "tailscale":
			if c.StateDir == "" {
				return fmt.Errorf("transport %s: tailscale requires state_dir", key)
			}
		default:
			return fmt.Errorf("transport %s: unsupported type %q", key, c.Type)
		}
	}
	for role, name := range cfg.Routes {
		switch role {
		case "dht", "metadata", "http", "tracker_udp":
		default:
			return fmt.Errorf("unknown network route %q", role)
		}
		if name == "direct" {
			continue
		}
		t, ok := cfg.Transports[name]
		if !ok {
			return fmt.Errorf("route %s: unknown transport %q", role, name)
		}
		if (role == "dht" || role == "tracker_udp") && t.Type == "http" {
			return fmt.Errorf("route %s requires UDP, unavailable over HTTP CONNECT", role)
		}
		if t.Type == "tailscale" && t.ExitNode == "" {
			return fmt.Errorf("transport %s: tailscale requires exit_node", name)
		}
	}
	return nil
}

func New(ctx context.Context, cfg Config) (*Manager, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Manager{ctx: ctx, cancel: cancel, cfg: cfg, active: make(map[string]Transport)}, nil
}

// Route initializes each selected tunnel at most once. No proxy can fall back to direct.
func (m *Manager) Route(role string) (Transport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	key, ok := m.cfg.Routes[role]
	if !ok {
		return nil, fmt.Errorf("missing network route %q", role)
	}
	if t, ok := m.active[key]; ok {
		return t, nil
	}
	cfg := m.cfg.Transports[key]
	if key == "direct" {
		cfg.Type = "direct"
	}
	var t Transport
	var err error
	switch cfg.Type {
	case "direct":
		t = &direct{Dialer: net.Dialer{Timeout: cfg.timeout()}}
	case "http", "socks5":
		t, err = newProxy(cfg)
	case "wireguard":
		t, err = newWireGuard(m.ctx, cfg)
	case "tailscale":
		t, err = newTailscale(m.ctx, cfg)
	default:
		err = errors.New("unknown transport")
	}
	if err != nil {
		return nil, fmt.Errorf("route %s via %s: %w", role, key, err)
	}
	m.active[key] = t
	return t, nil
}

func (m *Manager) Close() error {
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	var err error
	for k, t := range m.active {
		if closer, ok := t.(io.Closer); ok {
			err = errors.Join(err, closer.Close())
		}
		delete(m.active, k)
	}
	return err
}

type direct struct {
	net.Dialer
	net.ListenConfig
}

func (*direct) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func checkTCP(network string) error {
	switch network {
	case "tcp", "tcp4", "tcp6":
		return nil
	}
	return fmt.Errorf("unsupported stream network %q", network)
}

func packetAddress(network, address string) (netip.AddrPort, error) {
	switch network {
	case "udp", "udp4", "udp6":
	default:
		return netip.AddrPort{}, fmt.Errorf("unsupported packet network %q", network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if host == "" {
		host = "0.0.0.0"
		if network == "udp6" {
			host = "::"
		}
	}
	ap, err := netip.ParseAddrPort(net.JoinHostPort(host, port))
	if err != nil {
		return netip.AddrPort{}, err
	}
	if !allowsFamily(network, ap.Addr()) {
		return netip.AddrPort{}, errors.New("bind address does not match network family")
	}
	return ap, nil
}
func allowsFamily(network string, a netip.Addr) bool {
	switch network {
	case "tcp4", "udp4":
		return a.Is4()
	case "tcp6", "udp6":
		return a.Is6()
	default:
		return true
	}
}
