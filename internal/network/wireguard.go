//go:build !light

package network

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

type wgConfig struct {
	ips     []netip.Addr
	servers []string
	mtu     int
	iface   map[string]string
	peers   []map[string]string
}

func parseWG(r io.Reader) (wgConfig, error) {
	c := wgConfig{mtu: 1420}
	var section map[string]string
	peer := false
	lines := bufio.NewScanner(r)
	for line := 1; lines.Scan(); line++ {
		data, _, _ := strings.Cut(lines.Text(), "#")
		data = strings.TrimSpace(strings.TrimPrefix(data, "\ufeff"))
		switch strings.ToLower(data) {
		case "":
			continue
		case "[interface]":
			if c.iface != nil {
				return c, errors.New("WireGuard config has duplicate [Interface]")
			}
			c.iface = make(map[string]string)
			section = c.iface
			continue
		case "[peer]":
			if c.iface == nil {
				return c, errors.New("WireGuard config needs [Interface] first")
			}
			peer = true
			section = make(map[string]string)
			c.peers = append(c.peers, section)
			continue
		}
		key, val, ok := strings.Cut(data, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if !ok || section == nil || val == "" {
			return c, fmt.Errorf("invalid WireGuard setting on line %d", line)
		}
		allowed := []string{"privatekey", "listenport", "address", "dns", "mtu"}
		if peer {
			allowed = []string{"publickey", "presharedkey", "endpoint", "persistentkeepalive", "allowedips"}
		}
		found := false
		for _, s := range allowed {
			if s == key {
				found = true
				break
			}
		}
		if !found {
			return c, fmt.Errorf("unsupported WireGuard field on line %d (no hooks or OS settings)", line)
		}
		if prev, exists := section[key]; exists {
			switch key {
			case "dns", "address", "allowedips":
				val = prev + "," + val
			default:
				return c, fmt.Errorf("duplicate WireGuard setting on line %d", line)
			}
		}
		section[key] = val
	}
	if err := lines.Err(); err != nil {
		return c, err
	}
	if c.iface["privatekey"] == "" || c.iface["address"] == "" || len(c.peers) == 0 {
		return c, errors.New("WireGuard requires PrivateKey, Address and at least one Peer")
	}
	if value := c.iface["mtu"]; value != "" {
		mtu, err := strconv.Atoi(value)
		if err != nil || mtu < 576 || mtu > 65535 {
			return c, errors.New("invalid WireGuard MTU")
		}
		c.mtu = mtu
	}
	for _, s := range strings.Split(c.iface["address"], ",") {
		s = strings.TrimSpace(s)
		ip, err := netip.ParseAddr(s)
		if err != nil {
			prefix, e := netip.ParsePrefix(s)
			if e != nil {
				return c, errors.New("invalid WireGuard Address")
			}
			ip = prefix.Addr()
		}
		c.ips = append(c.ips, ip)
	}
	if dns := c.iface["dns"]; dns != "" {
		for _, s := range strings.Split(dns, ",") {
			c.servers = append(c.servers, strings.TrimSpace(s))
		}
	}
	return c, nil
}

// Translate wg-quick data fields into a userspace device's UAPI settings.
// No external binary runs and no host routing, DNS or firewall setting is changed.
func (c wgConfig) uapi(ctx context.Context) (string, error) {
	var b strings.Builder
	key := func(field, s string) error {
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(raw) != 32 {
			return fmt.Errorf("invalid WireGuard %s", field)
		}
		fmt.Fprintf(&b, "%s=%s\n", field, hex.EncodeToString(raw))
		return nil
	}
	number := func(field, s string) error {
		if s == "" {
			return nil
		}
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return fmt.Errorf("invalid WireGuard %s", field)
		}
		fmt.Fprintf(&b, "%s=%d\n", field, n)
		return nil
	}
	if err := key("private_key", c.iface["privatekey"]); err != nil {
		return "", err
	}
	if err := number("listen_port", c.iface["listenport"]); err != nil {
		return "", err
	}
	for _, p := range c.peers {
		if err := key("public_key", p["publickey"]); err != nil {
			return "", err
		}
		if p["presharedkey"] != "" {
			if err := key("preshared_key", p["presharedkey"]); err != nil {
				return "", err
			}
		}
		if err := number("persistent_keepalive_interval", p["persistentkeepalive"]); err != nil {
			return "", err
		}
		host, port, err := net.SplitHostPort(p["endpoint"])
		n, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || portErr != nil || n == 0 {
			return "", errors.New("invalid WireGuard Endpoint")
		}
		// The VPN endpoint is a control-plane host. All application names use tunnel DNS.
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return "", errors.New("unable to resolve WireGuard endpoint")
		}
		fmt.Fprintf(&b, "endpoint=%s\n", netip.AddrPortFrom(ips[0].Unmap(), uint16(n)))
		for _, s := range strings.Split(p["allowedips"], ",") {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(s))
			if err != nil {
				return "", errors.New("invalid WireGuard AllowedIPs")
			}
			fmt.Fprintf(&b, "allowed_ip=%s\n", prefix.Masked())
		}
	}
	return b.String(), nil
}
func newWireGuard(ctx context.Context, cfg TransportConfig) (Transport, error) {
	f, err := os.Open(cfg.ConfigFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	parsed, err := parseWG(f)
	if err != nil {
		return nil, err
	}
	if cfg.MTU != 0 {
		parsed.mtu = cfg.MTU
	}
	if len(cfg.DNS) > 0 {
		parsed.servers = cfg.DNS
	}
	servers, err := dnsServers(parsed.servers)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout())
	defer cancel()
	uapi, err := parsed.uapi(ctx)
	if err != nil {
		return nil, err
	}
	tun, n, err := netstack.CreateNetTUN(parsed.ips, nil, parsed.mtu)
	if err != nil {
		return nil, err
	}
	dev := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	if err = dev.IpcSet(uapi); err != nil {
		dev.Close()
		return nil, errors.New("rejected WireGuard device configuration")
	}
	if err = dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}
	return &tunnel{
		ips: parsed.ips, servers: servers, timeout: cfg.timeout(),
		dial: func(ctx context.Context, _ string, addr string) (net.Conn, error) {
			ap, err := netip.ParseAddrPort(addr)
			if err != nil {
				return nil, err
			}
			c, err := n.DialContextTCPAddrPort(ctx, ap)
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		listen: func(_ string, ap netip.AddrPort) (net.PacketConn, error) {
			pc, err := n.ListenUDPAddrPort(ap)
			if err != nil {
				return nil, err
			}
			return pc, nil
		},
		close: func() error { dev.Close(); return nil },
	}, nil
}
