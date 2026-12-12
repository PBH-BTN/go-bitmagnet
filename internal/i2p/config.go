// Package i2p keeps an independent I2P Destination and SAM session. Imported
// I2P magnets, tracker's 32-byte peer IDs and DHT contacts stay on I2P.
package i2p

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type RouterConfig struct {
	Mode           string `yaml:"mode"`
	Implementation string `yaml:"implementation"`
}
type SAMConfig struct {
	Address      string `yaml:"address"`
	UDPPort      int    `yaml:"udp_port"`
	CallbackHost string `yaml:"callback_host"`
}
type DHTConfig struct {
	Enabled        bool     `yaml:"enabled"`
	Port           int      `yaml:"port"`
	BootstrapNodes []string `yaml:"bootstrap_nodes"`
}
type Config struct {
	Enabled      bool         `yaml:"enabled"`
	Router       RouterConfig `yaml:"router"`
	SAM          SAMConfig    `yaml:"sam"`
	IdentityFile string       `yaml:"identity_file"`
	DHT          DHTConfig    `yaml:"dht"`
	Trackers     []string     `yaml:"trackers"`
}

func DefaultConfig() Config {
	return Config{
		Router:       RouterConfig{Mode: "external", Implementation: "java-i2p"},
		SAM:          SAMConfig{Address: "127.0.0.1:7656", UDPPort: 7655},
		IdentityFile: "./data/i2p/destination.key",
		DHT:          DHTConfig{Port: 48981},
	}
}

func (cfg Config) Validate() error {
	if !cfg.Enabled {
		return nil
	}
	if cfg.Router.Mode != "external" && cfg.Router.Mode != "managed" {
		return errors.New("i2p.router.mode must be external or managed")
	}
	if cfg.Router.Mode == "managed" && cfg.Router.Implementation != "java-i2p" {
		return errors.New("managed I2P requires java-i2p")
	}
	if cfg.IdentityFile == "" {
		return errors.New("missing i2p.identity_file")
	}
	if host, port, ok := hostPort(cfg.SAM.Address); !ok || host == "" || port == 0 {
		return errors.New("invalid i2p.sam.address")
	}
	if cfg.DHT.Enabled {
		if cfg.SAM.UDPPort < 1 || cfg.SAM.UDPPort > 65535 || cfg.DHT.Port < 1 || cfg.DHT.Port > 65534 {
			return errors.New("invalid I2P DHT or SAM UDP port")
		}
		if cfg.SAM.CallbackHost != "" {
			if host, err := netip.ParseAddr(cfg.SAM.CallbackHost); err != nil || host.Zone() != "" {
				return errors.New("i2p.sam.callback_host must be an IP address")
			}
		}
		if len(cfg.DHT.BootstrapNodes) == 0 {
			return errors.New("I2P DHT requires i2p.dht.bootstrap_nodes containing a .i2p query endpoint")
		}
		for _, addr := range cfg.DHT.BootstrapNodes {
			host, port, ok := hostPort(addr)
			if !ok || !i2pHost(host) || port == 65535 {
				return errors.New("I2P DHT bootstrap nodes require .i2p host and query port 1..65534")
			}
		}
	}
	for _, tr := range cfg.Trackers {
		if _, err := trackerURL(tr); err != nil {
			return err
		}
	}
	return nil
}

func hostPort(s string) (string, int, bool) {
	host, port, e := net.SplitHostPort(s)
	n, err := strconv.ParseUint(port, 10, 16)
	return host, int(n), e == nil && err == nil && n > 0
}

var i2p64 = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-~")
var hostname = regexp.MustCompile(`(?i)^[a-z0-9-]+(?:\.[a-z0-9-]+)*\.i2p$`)

func keyBytes(s string) []byte {
	if len(s) < 516 || len(s) > 4096 || strings.ContainsAny(s, "\r\n") {
		return nil
	}
	raw, err := i2p64.DecodeString(s)
	if err != nil || len(raw) < 387 {
		return nil
	}
	return raw
}

func destination(s string) []byte {
	raw := keyBytes(s)
	// A public Destination ends after the certificate. Reject private-key
	// material here so it can never be included in a tracker announcement.
	if raw == nil || len(raw) != 387+int(binary.BigEndian.Uint16(raw[385:387])) {
		return nil
	}
	return raw
}

func i2pHost(host string) bool {
	return len(host) <= 255 && hostname.MatchString(host) || destination(strings.TrimSuffix(host, ".i2p")) != nil
}
func trackerURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || !i2pHost(u.Hostname()) {
		return nil, errors.New("I2P requires an HTTP tracker inside .i2p")
	}
	if u.Port() != "" {
		if _, _, ok := hostPort(u.Host); !ok {
			return nil, errors.New("invalid tracker port")
		}
	}
	return u, nil
}
