package i2p

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"magnetharvester/internal/crawler"
	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

// Run serializes I2P lookups over one long-lived identity. All network I/O is
// restricted to the configured SAM bridge. This channel is separate from the
// public crawler seed channel, even when a hash is known in both networks.
func Run(ctx context.Context, cfg Config, cc crawler.Config, h crawler.Hooks, magnets <-chan string) error {
	if !cfg.Enabled {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if h.Claim == nil || h.Fail == nil || h.Store == nil {
		return errors.New("missing I2P claim/store/fail hooks")
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := openSession(ctx, cfg)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.dht != nil {
		stop := context.AfterFunc(ctx, func() { s.dht.udp.Close() })
		defer stop()
	}
	lost := make(chan error, 1)
	go func() {
		for {
			if _, err := s.control.line(); err != nil {
				lost <- err
				cancel()
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			select {
			case err := <-lost:
				return err
			default:
				return ctx.Err()
			}
		case magnet, ok := <-magnets:
			if !ok {
				return nil
			}
			m, err := parseMagnet(magnet)
			if err != nil || !h.Claim(m.hash) {
				continue
			}
			wait, stop := context.WithTimeout(ctx, 3*time.Minute)
			t, err := s.retrieve(wait, m, cc)
			stop()
			if err != nil && ctx.Err() != nil && parent.Err() == nil {
				// The supervisor will re-open SAM. Do not cool down a hash
				// solely because our own router connection was interrupted.
				if h.Requeue == nil || !h.Requeue(m.hash, magnet) {
					h.Fail(m.hash)
				}
				return <-lost
			}
			if err != nil || t.Private || h.Store(parent, m.hash, t) != nil {
				h.Fail(m.hash)
			}
		}
	}
}

type request struct {
	hash, v1, v2    string
	peers, trackers []string
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func parseMagnet(s string) (request, error) {
	var m request
	if len(s) == 40 || len(s) == 64 {
		if _, err := hex.DecodeString(s); err == nil {
			if len(s) == 40 {
				s = "magnet:?xt=urn:btih:" + s
			} else {
				s = "magnet:?xt=urn:btmh:1220" + s
			}
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "magnet" {
		return m, errors.New("invalid I2P magnet")
	}
	q := u.Query()
	for _, xt := range q["xt"] {
		xt = strings.ToLower(xt)
		var slot *string
		var hash string
		switch {
		case strings.HasPrefix(xt, "urn:btih:"):
			hash = strings.TrimPrefix(xt, "urn:btih:")
			if len(hash) == 32 {
				digest, err := b32.DecodeString(strings.ToUpper(hash))
				if err != nil {
					return m, err
				}
				hash = hex.EncodeToString(digest)
			}
			if len(hash) != 40 {
				return m, errors.New("invalid btih")
			}
			slot = &m.v1
		case strings.HasPrefix(xt, "urn:btmh:1220"):
			hash = strings.TrimPrefix(xt, "urn:btmh:1220")
			if len(hash) != 64 {
				return m, errors.New("invalid btmh")
			}
			slot = &m.v2
		default:
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return m, err
		}
		if *slot != "" && *slot != hash {
			return m, errors.New("conflicting magnet digests")
		}
		*slot = hash
		if m.hash == "" {
			m.hash = hash
		}
	}
	if m.hash == "" {
		return m, errors.New("I2P magnet has no digest")
	}
	for _, p := range q["x.pe"] {
		if host, _, ok := hostPort(p); ok {
			p = host
		}
		if i2pHost(p) {
			m.peers = append(m.peers, p)
		}
	}
	for _, tr := range q["tr"] {
		if _, err := trackerURL(tr); err == nil {
			m.trackers = append(m.trackers, tr)
		}
	}
	return m, nil
}

func (s *session) retrieve(ctx context.Context, m request, cc crawler.Config) (model.Torrent, error) {
	target, _ := hex.DecodeString(m.hash)
	tried := map[string]bool{}
	attempt := func(peers []string) (model.Torrent, bool) {
		for i := 0; i < len(peers); i++ {
			p := peers[i]
			if ctx.Err() != nil || len(tried) >= 8 {
				break
			}
			if tried[p] || strings.TrimSuffix(p, ".i2p") == s.dest {
				continue
			}
			tried[p] = true
			w, cancel := context.WithTimeout(ctx, max(time.Duration(cc.MetadataTimeoutMS)*time.Millisecond, 30*time.Second))
			c, err := s.stream(w, p, 0)
			if err != nil {
				cancel()
				continue
			}
			t, additional, err := crawler.FetchI2PInfo(w, c, target, cc.MaxMetadataBytes, cc.SaveFilesThreshold)
			c.Close()
			cancel()
			if err == nil && t.Private {
				// Private is an authenticated property of this info hash.
				// Stop immediately, even if other contacts were queued.
				return t, true
			}
			for _, hash := range additional {
				peers = append(peers, base32Name(hash[:]))
			}
			if err != nil || (m.v1 != "" && m.v1 != t.V1) || (m.v2 != "" && m.v2 != t.V2) {
				continue
			}
			return t, true
		}
		return model.Torrent{}, false
	}
	if t, ok := attempt(m.peers); ok {
		return t, nil
	}
	for i, tr := range append(m.trackers, s.cfg.Trackers...) {
		if ctx.Err() != nil || i >= 4 {
			break
		}
		peers, err := s.tracker(ctx, tr, target[:20])
		if err == nil {
			if t, ok := attempt(peers); ok {
				return t, nil
			}
		}
	}
	if s.dht != nil && ctx.Err() == nil {
		if t, ok := attempt(s.lookupPeers(ctx, target)); ok {
			return t, nil
		}
	}
	return model.Torrent{}, errors.New("no eligible I2P metadata peer")
}

func base32Name(hash []byte) string { return strings.ToLower(b32.EncodeToString(hash)) + ".b32.i2p" }

// tracker writes a single bounded HTTP request directly on the SAM stream.
// Do not use a default HTTP client or follow redirects outside the tunnel.
func (s *session) tracker(ctx context.Context, raw string, hash []byte) ([]string, error) {
	endpoint, err := trackerURL(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var client [20]byte
	rand.Read(client[:])
	q := endpoint.Query()
	q.Set("info_hash", string(hash))
	q.Set("peer_id", string(client[:]))
	q.Set("ip", s.dest+".i2p")
	q.Set("port", "6881")
	q.Set("compact", "1")
	q.Set("uploaded", "0")
	q.Set("downloaded", "0")
	q.Set("left", "1")
	q.Set("event", "started")
	q.Set("numwant", "16")
	endpoint.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	body, err := s.announce(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	// We don't seed. Remove our short-lived registration, even if decoding
	// the tracker response fails. A stopped event alone may yield no peers.
	q.Set("event", "stopped")
	q.Set("numwant", "0")
	endpoint.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	_, _ = s.announce(ctx, endpoint)
	return trackerPeers(body)
}

func (s *session) announce(ctx context.Context, endpoint *url.URL) ([]byte, error) {
	port, _ := strconv.Atoi(endpoint.Port())
	c, err := s.stream(ctx, endpoint.Hostname(), port)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Close = true
	req.Header.Set("User-Agent", "MagnetHarvester")
	if err = req.Write(c); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(c, 1<<20)), req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("I2P tracker rejected announce")
	}
	return io.ReadAll(resp.Body)
}

func trackerPeers(body []byte) ([]string, error) {
	d, tail, err := bencode.Message(body)
	if err != nil || len(tail) != 0 || d["failure reason"] != nil {
		return nil, errors.New("invalid I2P tracker response")
	}
	var peers []string
	switch p := d["peers"].(type) {
	case []byte:
		if len(p)%32 != 0 {
			return nil, errors.New("invalid I2P compact peer list")
		}
		for len(p) >= 32 && len(peers) < 32 {
			peers = append(peers, base32Name(p[:32]))
			p = p[32:]
		}
	case []any:
		for _, v := range p {
			if len(peers) >= 32 {
				break
			}
			entry, _ := v.(bencode.Dict)
			host := string(entry.Bytes("ip"))
			if i2pHost(host) {
				peers = append(peers, host)
			}
		}
	}
	return peers, nil
}
