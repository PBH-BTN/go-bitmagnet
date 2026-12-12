//go:build !light

package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

func startTail(ctx context.Context, cfg TransportConfig, interactive io.Writer) (*tsnet.Server, *ipnstate.Status, error) {
	if cfg.Type != "tailscale" || cfg.StateDir == "" {
		return nil, nil, errors.New("a tailscale transport with a private state_dir is required")
	}
	if err := os.MkdirAll(cfg.StateDir, 0700); err != nil {
		return nil, nil, err
	}
	// Login links are credentials. Send them only to the explicit login command.
	var shown sync.Once
	s := &tsnet.Server{Hostname: cfg.Hostname, Dir: cfg.StateDir, ControlURL: cfg.ControlURL, AuthKey: cfg.AuthKey,
		UserLogf: func(format string, args ...any) {
			if interactive != nil && strings.Contains(format, "go to: %s") && len(args) == 1 {
				shown.Do(func() { fmt.Fprintln(interactive, "Tailscale login:", args[0]) })
			}
		},
	}
	if err := s.Start(); err != nil {
		return nil, nil, err
	}
	status, err := s.Up(ctx)
	if err != nil {
		_ = s.Close()
		if ctx.Err() != nil {
			return nil, nil, fmt.Errorf("tailscale not ready, run the login command or check the auth key: %w", ctx.Err())
		}
		return nil, nil, err
	}
	return s, status, nil
}

func TailscaleAdmin(ctx context.Context, cfg TransportConfig, action string, out io.Writer) error {
	var interactive io.Writer
	switch action {
	case "login":
		interactive = out
	case "exits":
	default:
		return errors.New("expected tailscale login or exits")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	server, status, err := startTail(ctx, cfg, interactive)
	if err != nil {
		return err
	}
	defer server.Close()
	if action == "login" {
		_, err = fmt.Fprintf(out, "Tailscale online: %v\n", status.TailscaleIPs)
		return err
	}
	var rows []string
	for _, p := range status.Peer {
		if p.ExitNodeOption {
			rows = append(rows, fmt.Sprintf("%s\t%s\t%v\tonline=%v", p.ID, p.DNSName, p.TailscaleIPs, p.Online))
		}
	}
	sort.Strings(rows)
	if len(rows) == 0 {
		return errors.New("no approved exit nodes on this tailnet")
	}
	_, err = fmt.Fprintln(out, strings.Join(rows, "\n"))
	return err
}

func chooseExit(status *ipnstate.Status, target string) (tailcfg.StableNodeID, error) {
	var id tailcfg.StableNodeID
	target = strings.TrimSuffix(strings.TrimSpace(target), ".")
	if target == "" {
		return "", errors.New("exit node required")
	}
	ip, _ := netip.ParseAddr(target)
	for _, p := range status.Peer {
		if !p.ExitNodeOption || p.ID == "" {
			continue
		}
		dns := strings.TrimSuffix(p.DNSName, ".")
		short, _, _ := strings.Cut(dns, ".")
		if string(p.ID) == target || strings.EqualFold(p.HostName, target) || strings.EqualFold(dns, target) || strings.EqualFold(short, target) || slices.Contains(p.TailscaleIPs, ip) {
			if id != "" && id != p.ID {
				return "", errors.New("ambiguous exit node; select by node ID")
			}
			id = p.ID
		}
	}
	if id == "" {
		return "", errors.New("exit node not found or not approved")
	}
	return id, nil
}

// Gate active flows on the chosen exit node; close them when it is withdrawn.
type exitGate struct {
	mu     sync.Mutex
	active bool
	conns  map[io.Closer]struct{}
}

func (g *exitGate) set(up bool) {
	g.mu.Lock()
	g.active = up
	if up {
		if g.conns == nil {
			g.conns = make(map[io.Closer]struct{})
		}
		g.mu.Unlock()
		return
	}
	prev := g.conns
	g.conns = nil
	g.mu.Unlock()
	for c := range prev {
		_ = c.Close()
	}
}
func (g *exitGate) allow(c io.Closer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active && c != nil {
		g.conns[c] = struct{}{}
	}
	return g.active
}
func (g *exitGate) forget(c io.Closer) {
	g.mu.Lock()
	delete(g.conns, c)
	g.mu.Unlock()
}

type exitConn struct {
	net.Conn
	gate *exitGate
}

func (c *exitConn) Close() error { c.gate.forget(c.Conn); return c.Conn.Close() }

type exitPacket struct {
	net.PacketConn
	gate     *exitGate
	canRoute func(netip.Addr) bool
}

func (c *exitPacket) Close() error { c.gate.forget(c.PacketConn); return c.PacketConn.Close() }
func (c *exitPacket) WriteTo(b []byte, addr net.Addr) (int, error) {
	dst, ok := addr.(*net.UDPAddr)
	if !ok || !c.gate.allow(nil) || !c.canRoute(dst.AddrPort().Addr().Unmap()) {
		return 0, errExit
	}
	return c.PacketConn.WriteTo(b, addr)
}

var errExit = errors.New("tailscale selected exit node or route unavailable")

// Both DNS-over-TCP and Peer streams use this function. The only available
// dial function takes an IP address and talks directly to the virtual stack.
func exitTCP(gate *exitGate, canRoute func(netip.Addr) bool, virtual func(context.Context, netip.AddrPort) (net.Conn, error)) dialFunc {
	return func(c context.Context, _ string, address string) (net.Conn, error) {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return nil, err
		}
		if !gate.allow(nil) || !canRoute(ap.Addr()) {
			return nil, errExit
		}
		stream, err := virtual(c, ap)
		if err != nil {
			return nil, err
		}
		if !gate.allow(stream) {
			_ = stream.Close()
			return nil, errExit
		}
		return &exitConn{stream, gate}, nil
	}
}

func exitReady(status *ipnstate.Status, id tailcfg.StableNodeID, target string) bool {
	if status == nil || status.BackendState != "Running" || status.ExitNodeStatus == nil || status.ExitNodeStatus.ID != id || !status.ExitNodeStatus.Online {
		return false
	}
	cur, err := chooseExit(status, target)
	return err == nil && cur == id
}

func newTailscale(ctx context.Context, cfg TransportConfig) (Transport, error) {
	servers, err := dnsServers(cfg.DNS)
	if err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(ctx, max(cfg.timeout(), 30*time.Second))
	defer cancel()
	s, st, err := startTail(startup, cfg, nil)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = s.Close()
		}
	}()
	id, err := chooseExit(st, cfg.ExitNode)
	if err != nil {
		return nil, err
	}
	client, err := s.LocalClient()
	if err != nil {
		return nil, err
	}
	_, err = client.EditPrefs(startup, &ipn.MaskedPrefs{
		Prefs:         ipn.Prefs{ExitNodeID: id},
		ExitNodeIDSet: true, ExitNodeIPSet: true, AutoExitNodeSet: true, ExitNodeAllowLANAccessSet: true, RouteAllSet: true,
	})
	if err != nil {
		return nil, err
	}
	// Use the virtual dialer directly. tsnet.Server.Dial can select the host
	// dialer during a route change if the destination no longer matches a peer.
	d := s.Sys().Dialer.Get()
	if d.UseNetstackForIP == nil || d.NetstackDialTCP == nil {
		return nil, errExit
	}
	check := func(c context.Context) bool {
		checkCtx, stop := context.WithTimeout(c, 3*time.Second)
		defer stop()
		status, err := client.Status(checkCtx)
		return err == nil && exitReady(status, id, cfg.ExitNode)
	}
	for !check(startup) {
		select {
		case <-startup.Done():
			return nil, errExit
		case <-time.After(250 * time.Millisecond):
		}
	}
	gate := new(exitGate)
	gate.set(true)
	watch, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer gate.set(false)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-ticker.C:
				gate.set(check(watch))
			}
		}
	}()
	success = true
	return &tunnel{
		ips: st.TailscaleIPs, servers: servers, timeout: cfg.timeout(),
		dial: exitTCP(gate, d.UseNetstackForIP, d.NetstackDialTCP),
		listen: func(network string, ap netip.AddrPort) (net.PacketConn, error) {
			if !gate.allow(nil) {
				return nil, errExit
			}
			pc, err := s.ListenPacket(network, ap.String())
			if err != nil {
				return nil, err
			}
			if !gate.allow(pc) {
				_ = pc.Close()
				return nil, errExit
			}
			return &exitPacket{pc, gate, d.UseNetstackForIP}, nil
		},
		close: func() error { stop(); <-done; return s.Close() },
	}, nil
}
