package crawler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

type job struct {
	key    string
	origin *client
	addr   netip.AddrPort
}

type runner struct {
	cfg     Config
	h       Hooks
	peer    Transport
	jobs    chan job
	clients []*client
	budget  byteBudget
}

// Run opens one UDP socket per selected address family. A fatal read error
// terminates all workers so a supervisor can rebuild a failed proxy association.
func Run(ctx context.Context, cfg Config, dht, peer Transport, h Hooks) error {
	if !cfg.Enabled {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if dht == nil || peer == nil || h.Claim == nil || h.Store == nil || h.Fail == nil {
		return errors.New("crawler requires both transports and claim/store/fail hooks")
	}
	ctx, cancel := context.WithCancel(ctx)
	ticker := time.NewTicker(time.Second / time.Duration(cfg.QueriesPerSecond))
	r := runner{cfg: cfg, h: h, peer: peer, jobs: make(chan job, cfg.MetadataWorkers*2), budget: byteBudget{available: cfg.MetadataInflightBytes}}
	var wg sync.WaitGroup
	defer func() {
		cancel()
		ticker.Stop()
		for _, c := range r.clients {
			c.socket.Close()
		}
		wg.Wait()
	}()
	for _, v6 := range []bool{false, true} {
		if v6 && !cfg.IPv6 || !v6 && !cfg.IPv4 {
			continue
		}
		network, bind := "udp4", "0.0.0.0:0"
		if v6 {
			network, bind = "udp6", "[::]:0"
		}
		conn, err := dht.ListenPacket(ctx, network, bind)
		if err != nil {
			return fmt.Errorf("DHT %s listener: %w", network, err)
		}
		c := &client{cfg: cfg, socket: conn, ipv6: v6, permit: ticker.C, pending: make(map[string]transaction)}
		rand.Read(c.id[:])
		r.clients = append(r.clients, c)
	}
	failures := make(chan error, len(r.clients))
	for _, c := range r.clients {
		wg.Go(func() { failures <- c.receive() })
		for range min(8, cfg.QueriesPerSecond) {
			wg.Go(func() { r.discover(ctx, c) })
		}
	}
	wg.Go(func() { r.bootstrap(ctx, dht) })
	for range cfg.MetadataWorkers {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-r.jobs:
					r.process(ctx, j)
				}
			}
		})
	}
	seeds := h.Seeds
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failures:
			return fmt.Errorf("DHT receive: %w", err)
		case hash, ok := <-seeds:
			if !ok {
				seeds = nil
				continue
			}
			// Keep servicing socket errors if metadata workers are backpressured.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case err := <-failures:
				return fmt.Errorf("DHT receive: %w", err)
			case r.jobs <- job{key: hash}:
			}
		}
	}
}

func (r *runner) bootstrap(ctx context.Context, dht Transport) {
	for {
		for _, address := range r.cfg.BootstrapNodes {
			if ctx.Err() != nil {
				return
			}
			host, port, _ := net.SplitHostPort(address)
			n, _ := strconv.ParseUint(port, 10, 16)
			ip, err := netip.ParseAddr(host)
			ips := []netip.Addr{ip}
			if err != nil {
				lookup, cancel := context.WithTimeout(ctx, time.Duration(r.cfg.QueryTimeoutMS)*time.Millisecond)
				ips, err = dht.LookupIP(lookup, host)
				cancel()
				if err != nil {
					continue
				}
			}
			for _, addr := range ips {
				ap := netip.AddrPortFrom(addr.Unmap(), uint16(n))
				if !r.cfg.allowed(ap) {
					continue
				}
				for _, c := range r.clients {
					if c.ipv6 == ap.Addr().Is6() {
						c.table.add(ap, [20]byte{}, r.cfg.MaxNodes)
					}
				}
			}
		}
		delay := 10 * time.Minute
		for _, c := range r.clients {
			c.table.mu.Lock()
			if len(c.table.nodes) == 0 {
				delay = 30 * time.Second
			}
			c.table.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (r *runner) discover(ctx context.Context, c *client) {
	for ctx.Err() == nil {
		n, method := c.table.reserve(time.Now(), r.cfg.BEP51)
		if method == "" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}
		var target [20]byte
		rand.Read(target[:])
		resp, _ := c.rpc(ctx, n.addr, method, bencode.Dict{"target": target[:]})
		c.table.finish(n.addr, method, resp)
		if resp == nil {
			continue
		}
		c.learn(resp)
		if method != "sample_infohashes" {
			continue
		}
		samples := resp.Bytes("samples")
		if len(samples)%20 != 0 {
			continue
		}
		for len(samples) >= 20 {
			j := job{key: hex.EncodeToString(samples[:20]), origin: c, addr: n.addr}
			select {
			case r.jobs <- j:
			case <-ctx.Done():
				return
			}
			samples = samples[20:]
		}
	}
}

func (r *runner) process(ctx context.Context, j job) {
	if len(j.key) != 40 && len(j.key) != 64 {
		return
	}
	key, err := hex.DecodeString(j.key)
	if err != nil || ctx.Err() != nil {
		return
	}
	j.key = hex.EncodeToString(key)
	claimed := r.h.Claim(j.key)
	if !claimed && (r.h.NeedScrape == nil || r.h.Scrape == nil || !r.h.NeedScrape(j.key)) {
		return
	}
	defer func() {
		if claimed {
			r.h.Fail(j.key)
		}
	}()
	tried := make(map[netip.AddrPort]bool)
	peers := make(map[netip.AddrPort]bool)
	clientIdx := 0
	// Prefer the original sampling node, then follow a bounded XOR lookup.
	// Seeds can arrive while bootstrap DNS is still in progress.
	until := time.Now().Add(time.Duration(r.cfg.QueryTimeoutMS) * time.Millisecond)
	for len(tried) < 6 && ctx.Err() == nil {
		c, to := j.origin, j.addr
		if len(tried) != 0 || c == nil {
			for range len(r.clients) {
				c = r.clients[clientIdx%len(r.clients)]
				clientIdx++
				to = c.table.closest(key[:20], tried)
				if to.IsValid() {
					break
				}
			}
		}
		if !to.IsValid() {
			if len(tried) > 0 || time.Now().After(until) {
				return
			}
			select {
			case <-time.After(100 * time.Millisecond):
				continue
			case <-ctx.Done():
				return
			}
		}
		tried[to] = true
		if !claimed {
			r.scrape(ctx, c, to, j.key, key[:20])
			return
		}
		resp, err := c.rpc(ctx, to, "get_peers", bencode.Dict{"info_hash": key[:20]})
		if err != nil {
			continue
		}
		c.learn(resp)
		values, _ := resp["values"].([]any)
		for _, v := range values {
			if ctx.Err() != nil || len(peers) >= 8 {
				return
			}
			raw, _ := v.([]byte)
			ap, ok := compact(raw)
			if !ok || !r.cfg.allowed(ap) || peers[ap] {
				continue
			}
			peers[ap] = true
			torrent, err := r.retrieve(ctx, ap, key)
			if err != nil {
				continue
			}
			// A private flag becomes known only after authenticating the metadata.
			if torrent.Private {
				return
			}
			torrent.Source = "dht"
			if err = r.h.Store(ctx, j.key, torrent); err != nil {
				return
			}
			claimed = false
			if r.h.Scrape != nil {
				r.scrape(ctx, c, to, j.key, key[:20])
			}
			return
		}
	}
}

func (r *runner) retrieve(ctx context.Context, ap netip.AddrPort, key []byte) (model.Torrent, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.cfg.MetadataTimeoutMS)*time.Millisecond)
	defer cancel()
	network := "tcp4"
	if ap.Addr().Is6() {
		network = "tcp6"
	}
	conn, err := r.peer.DialContext(ctx, network, ap.String())
	if err != nil {
		return model.Torrent{}, err
	}
	defer conn.Close()
	return fetch(ctx, conn, key, r.cfg.MaxMetadataBytes, r.cfg.SaveFilesThreshold, &r.budget, nil)
}

func (r *runner) scrape(ctx context.Context, c *client, to netip.AddrPort, hash string, wire []byte) {
	d, err := c.rpc(ctx, to, "get_peers", bencode.Dict{"info_hash": wire, "scrape": 1})
	if err != nil {
		return
	}
	sd, sok := estimate(d.Bytes("BFsd"))
	pe, pok := estimate(d.Bytes("BFpe"))
	if sok && pok {
		r.h.Scrape(hash, sd, pe)
	}
}
