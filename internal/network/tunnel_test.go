//go:build !light

package network

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestUnreachableExitStopsDNSAndPeers(t *testing.T) {
	st := &ipnstate.Status{
		BackendState:   "Running",
		Peer:           map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): {ID: "one", HostName: "selected", ExitNodeOption: true}},
		ExitNodeStatus: &ipnstate.ExitNodeStatus{ID: "one", Online: true},
	}
	gate := new(exitGate)
	gate.set(exitReady(st, "one", "selected"))
	if !gate.allow(nil) {
		t.Fatal("approved exit not ready")
	}
	var attempts atomic.Int32
	for _, offline := range []bool{true, false} {
		st.ExitNodeStatus.Online = !offline
		gate.set(exitReady(st, "one", "selected"))
		tr := tunnel{servers: []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:53")}, timeout: time.Second,
			dial: exitTCP(gate, func(netip.Addr) bool { return offline }, func(context.Context, netip.AddrPort) (net.Conn, error) {
				attempts.Add(1)
				return nil, errors.New("unexpected dial")
			})}
		if _, err := tr.LookupIP(t.Context(), "localhost"); !errors.Is(err, errExit) {
			t.Fatalf("DNS fallback: %v", err)
		}
		if _, err := tr.DialContext(t.Context(), "tcp", "192.0.2.2:80"); !errors.Is(err, errExit) {
			t.Fatalf("peer fallback: %v", err)
		}
	}
	if attempts.Load() != 0 {
		t.Fatalf("allowed %d dials to an unreachable exit", attempts.Load())
	}
}

func TestExitChoiceAndRevocation(t *testing.T) {
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): {
		ID: "node1", HostName: "alpha", DNSName: "alpha.tail.example.", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.100.1.1")}, ExitNodeOption: true,
	}}}
	for _, name := range []string{"alpha", "alpha.tail.example", "node1", "100.100.1.1"} {
		if id, err := chooseExit(st, name); err != nil || id != "node1" {
			t.Fatalf("exit %s: %v %v", name, id, err)
		}
	}
	duplicate := &ipnstate.PeerStatus{ID: "node2", HostName: "alpha", ExitNodeOption: true}
	st.Peer[key.NewNode().Public()] = duplicate
	if _, err := chooseExit(st, "alpha"); err == nil {
		t.Fatal("ambiguous name")
	}
	duplicate.ExitNodeOption = false
	if _, err := chooseExit(st, "node2"); err == nil {
		t.Fatal("not approved")
	}
	gate := new(exitGate)
	gate.set(true)
	a, b := net.Pipe()
	defer b.Close()
	if !gate.allow(a) {
		t.Fatal("gate not ready")
	}
	gate.set(false)
	if gate.allow(nil) {
		t.Fatal("exit failed open")
	}
	_ = b.SetDeadline(time.Now().Add(time.Second))
	if _, err := b.Write([]byte{0}); err == nil {
		t.Fatal("stale connection was not closed")
	}
}

func TestWireGuardNoShell(t *testing.T) {
	_, err := parseWG(strings.NewReader("[Interface]\nPostUp = unwanted\n"))
	if err == nil {
		t.Fatal("unsafe hook allowed")
	}
}

// Both encrypted WireGuard endpoints run in this test process. Only loopback
// carries encrypted datagrams. Neither device installs a system interface.
func TestWireGuardLoopback(t *testing.T) {
	var priv, pub [2]string
	var ports [2]int
	var reserved [2]*net.UDPConn
	for i := range 2 {
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv[i] = base64.StdEncoding.EncodeToString(key.Bytes())
		pub[i] = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
		reserved[i], err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer reserved[i].Close()
		ports[i] = reserved[i].LocalAddr().(*net.UDPAddr).Port
	}
	dir := t.TempDir()
	var pcs [2]net.PacketConn
	for i := range 2 {
		file := filepath.Join(dir, fmt.Sprintf("%d.conf", i))
		cfg := fmt.Sprintf("[Interface]\nPrivateKey = %s\nListenPort = %d\nAddress = 192.0.2.%d/32\nMTU = 1380\n[Peer]\nPublicKey = %s\nEndpoint = 127.0.0.1:%d\nAllowedIPs = 192.0.2.%d/32\n", priv[i], ports[i], i+1, pub[1-i], ports[1-i], 2-i)
		if err := os.WriteFile(file, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		reserved[i].Close()
		tr, err := newWireGuard(t.Context(), TransportConfig{Type: "wireguard", ConfigFile: file})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.(*tunnel).Close()
		pc, err := tr.ListenPacket(t.Context(), "udp4", "0.0.0.0:6881")
		if err != nil {
			t.Fatal(err)
		}
		pcs[i] = pc
		defer pc.Close()
		_ = pc.SetDeadline(time.Now().Add(6 * time.Second))
	}
	for i := range 2 {
		if _, err := pcs[i].WriteTo([]byte("DHT"), pcs[1-i].LocalAddr()); err != nil {
			t.Fatal(err)
		}
		var b [16]byte
		n, src, err := pcs[1-i].ReadFrom(b[:])
		if err != nil || src.String() != pcs[i].LocalAddr().String() || string(b[:n]) != "DHT" {
			t.Fatalf("source %v payload %x err %v", src, b[:n], err)
		}
	}
}
