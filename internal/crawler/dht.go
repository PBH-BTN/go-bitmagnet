package crawler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
	"net"
	"net/netip"
	"sync"
	"time"

	"magnetharvester/internal/metainfo/bencode"
)

// DHT replies are untrusted. Do not follow peer or node referrals to local,
// documentation, shared, reserved, or multicast address ranges.
var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
}
var globalV6 = netip.MustParsePrefix("2000::/3")

func (cfg Config) allowed(a netip.AddrPort) bool {
	ip := a.Addr().Unmap()
	if a.Port() == 0 || !ip.IsValid() || ip.Zone() != "" || (ip.Is4() && !cfg.IPv4) || (ip.Is6() && !cfg.IPv6) {
		return false
	}
	if ip.IsLoopback() {
		return cfg.AllowLoopback
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalV6.Contains(ip)) {
		return false
	}
	for _, p := range excluded {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type transaction struct {
	addr netip.AddrPort
	ch   chan bencode.Dict
}

type client struct {
	cfg     Config
	socket  net.PacketConn
	ipv6    bool
	id      [20]byte
	permit  <-chan time.Time
	mu      sync.Mutex
	pending map[string]transaction
	table   routingTable
}

func (c *client) receive() error {
	var buf [65536]byte
	for {
		n, source, err := c.socket.ReadFrom(buf[:])
		if err != nil {
			return err
		}
		if n == 0 || n > 8192 || source == nil {
			continue
		}
		from, err := netip.ParseAddrPort(source.String())
		if err != nil {
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if !c.cfg.allowed(from) {
			continue
		}
		// Response byte strings live past the next ReadFrom call.
		d, tail, err := bencode.Message(bytes.Clone(buf[:n]))
		if err != nil || len(tail) != 0 || len(d.Bytes("t")) != 8 {
			continue
		}
		c.mu.Lock()
		wait, ok := c.pending[string(d.Bytes("t"))]
		c.mu.Unlock()
		if !ok || wait.addr != from {
			continue
		}
		response := d.Dict("r")
		switch string(d.Bytes("y")) {
		case "e":
			response = nil
		case "r":
			if len(response.Bytes("id")) != 20 {
				continue
			}
		default:
			continue
		}
		select {
		case wait.ch <- response:
		default:
		}
	}
}

func (c *client) rpc(ctx context.Context, to netip.AddrPort, method string, args bencode.Dict) (bencode.Dict, error) {
	if !c.cfg.allowed(to) || to.Addr().Is6() != c.ipv6 {
		return nil, errors.New("ineligible DHT destination")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.permit:
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.cfg.QueryTimeoutMS)*time.Millisecond)
	defer cancel()
	var nonce [8]byte
	rand.Read(nonce[:])
	tid := string(nonce[:])
	wait := transaction{addr: to, ch: make(chan bencode.Dict, 1)}
	c.mu.Lock()
	c.pending[tid] = wait
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, tid); c.mu.Unlock() }()
	args["id"] = c.id[:]
	// BEP 43: no inbound reachability or announces required for this indexer.
	msg := bencode.Encode(bencode.Dict{"a": args, "q": method, "ro": 1, "t": tid, "y": "q"})
	if _, err := c.socket.WriteTo(msg, net.UDPAddrFromAddrPort(to)); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case d := <-wait.ch:
		if d == nil {
			return nil, errors.New("DHT RPC rejected")
		}
		return d, nil
	}
}

func compact(b []byte) (netip.AddrPort, bool) {
	if len(b) != 6 && len(b) != 18 {
		return netip.AddrPort{}, false
	}
	ip, ok := netip.AddrFromSlice(b[:len(b)-2])
	if !ok || ip.Is4In6() {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[len(b)-2:])), true
}

// Learn only same-family referrals. Each address family has its own node ID,
// socket, transaction table and sample schedule.
func (c *client) learn(d bencode.Dict) {
	raw, step := d.Bytes("nodes"), 26
	if c.ipv6 {
		raw, step = d.Bytes("nodes6"), 38
	}
	if len(raw)%step != 0 {
		return
	}
	for len(raw) >= step {
		if ap, ok := compact(raw[20:step]); ok && c.cfg.allowed(ap) && ap.Addr().Is6() == c.ipv6 {
			c.table.add(ap, [20]byte(raw[:20]), c.cfg.MaxNodes)
		}
		raw = raw[step:]
	}
}

type node struct {
	addr                 netip.AddrPort
	id                   [20]byte
	busy                 bool
	nextFind, nextSample time.Time
}
type routingTable struct {
	mu     sync.Mutex
	nodes  []node
	index  map[netip.AddrPort]int
	cursor int
}

func (t *routingTable) add(ap netip.AddrPort, id [20]byte, capacity int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.index == nil {
		t.index = make(map[netip.AddrPort]int)
	}
	if _, exists := t.index[ap]; exists {
		return
	}
	if len(t.nodes) >= capacity {
		return
	}
	t.index[ap] = len(t.nodes)
	t.nodes = append(t.nodes, node{addr: ap, id: id})
}

// reserve rotates through nodes. Each node has independent find and sample
// clocks so a large BEP 51 interval never blocks neighbourhood discovery.
func (t *routingTable) reserve(now time.Time, sample bool) (node, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for range len(t.nodes) {
		i := t.cursor % len(t.nodes)
		t.cursor = i + 1
		n := &t.nodes[i]
		if n.busy {
			continue
		}
		method := ""
		if !n.nextFind.After(now) {
			method = "find_node"
		} else if sample && !n.nextSample.After(now) {
			method = "sample_infohashes"
		}
		if method != "" {
			n.busy = true
			return *n, method
		}
	}
	return node{}, ""
}

func (t *routingTable) finish(ap netip.AddrPort, method string, r bencode.Dict) {
	t.mu.Lock()
	defer t.mu.Unlock()
	i, ok := t.index[ap]
	if !ok {
		return
	}
	n := &t.nodes[i]
	n.busy = false
	now := time.Now()
	if method == "find_node" {
		if r == nil && !n.nextSample.After(now) {
			last := len(t.nodes) - 1
			t.nodes[i] = t.nodes[last]
			t.index[t.nodes[i].addr] = i
			t.nodes = t.nodes[:last]
			delete(t.index, ap)
			return
		}
		n.nextFind = now.Add(5 * time.Minute)
	} else {
		interval, valid := r.Int("interval")
		if !valid || interval < 0 || interval > 21600 || r.Bytes("samples") == nil {
			interval = 21600
		}
		n.nextSample = now.Add(time.Duration(max(interval, 1)) * time.Second)
	}
	if id := r.Bytes("id"); len(id) == 20 {
		n.id = [20]byte(id)
	}
}

func (t *routingTable) closest(key []byte, tried map[netip.AddrPort]bool) netip.AddrPort {
	t.mu.Lock()
	defer t.mu.Unlock()
	var best netip.AddrPort
	var distance [20]byte
	for _, n := range t.nodes {
		if tried[n.addr] {
			continue
		}
		var xor [20]byte
		for i := range xor {
			xor[i] = n.id[i] ^ key[i]
		}
		if !best.IsValid() || bytes.Compare(xor[:], distance[:]) < 0 {
			best = n.addr
			distance = xor
		}
	}
	return best
}

// BEP 33. A saturated or malformed bloom filter gives an unknown count.
func estimate(b []byte) (uint32, bool) {
	if len(b) != 256 {
		return 0, false
	}
	const m = 2048
	zeros := m
	for _, v := range b {
		zeros -= bits.OnesCount8(v)
	}
	if zeros == 0 {
		return 0, false
	}
	if zeros == m {
		return 0, true
	}
	n := math.Log(float64(zeros)/m) / (2 * math.Log1p(-1.0/m))
	return uint32(math.Round(n)), true
}
