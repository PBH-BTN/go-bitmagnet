package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"magnetharvester/internal/classifier"
	"magnetharvester/internal/config"
	"magnetharvester/internal/crawler"
	"magnetharvester/internal/jobs"
	"magnetharvester/internal/metainfo"
	"magnetharvester/internal/model"
	"magnetharvester/internal/writer"
)

type Catalog interface {
	writer.Sink
	Search(context.Context, model.Search) (model.Result, error)
	Detail(context.Context, string, string) (model.Torrent, error)
	Ping(context.Context) error
}
type Service struct {
	jobs    *jobs.Store
	local   *localContent
	edits   sync.Mutex
	engine  *classifier.Engine
	blocked atomic.Pointer[map[string]bool]
	Catalog
	cfg                                config.Config
	q                                  *writer.Queue
	idx                                *index
	started                            time.Time
	seeds, magnets                     chan string
	seedMu                             sync.Mutex
	dbOK                               atomic.Bool
	discovered, hits, failed, imported atomic.Uint64
}

func Open(c config.Config, db Catalog) (*Service, error) {
	var engine *classifier.Engine
	var local *localContent
	if c.Mode != "basic" {
		var err error
		local = newLocalContent(c.Classifier.LocalCacheSize)
		opts := ClassifierOptions(c)
		opts.Lookup = local.lookup
		engine, err = classifier.New(opts)
		if err != nil {
			return nil, err
		}
	}
	dataset := sha256.Sum256([]byte(c.ClickHouse.Address + "/" + c.ClickHouse.Database))
	state := filepath.Join(c.Writer.WAL.Directory, fmt.Sprintf("%x", dataset[:12]))
	wc := c.Writer
	if c.Mode == "basic" {
		c.Crawler.SaveFilesThreshold = 0
		wc.Basic = true
		state = filepath.Join(state, "basic")
	}
	wc.WAL.Directory = state
	idx := newIndex(c, filepath.Join(state, "known.jsonl"))
	if e := idx.load(); e != nil {
		slog.Warn("cache snapshot ignored", "error", e)
	}
	srv := &Service{Catalog: db, cfg: c, idx: idx, started: time.Now(), seeds: make(chan string, min(c.Cache.Pending, 4096)), magnets: make(chan string, min(c.Cache.Pending, 512))}
	srv.engine = engine
	srv.local = local
	q, err := writer.Open(wc, db, c.Cache.Pending, c.Cache.Activity, func(t model.Torrent) { idx.publish(t, true); local.remember(t) }, func(t model.Torrent) { idx.publish(t, false) })
	if err != nil {
		return nil, err
	}
	srv.q = q
	if c.Mode == "full" {
		srv.jobs, err = jobs.Open(state)
		if err != nil {
			_ = q.Close(context.Background())
			return nil, err
		}
	}
	return srv, nil
}
func (s *Service) Close(ctx context.Context) error {
	return errors.Join(s.jobs.Close(), s.q.Close(ctx), s.idx.save())
}
func (s *Service) I2PMagnets() <-chan string { return s.magnets }
func (s *Service) Monitor(ctx context.Context) {
	updated := time.Now()
	for ctx.Err() == nil {
		op, cancel := context.WithTimeout(ctx, 5*time.Second)
		s.dbOK.Store(s.Ping(op) == nil)
		if s.cfg.Mode == "full" && s.dbOK.Load() && time.Since(updated) > 5*time.Minute {
			if err := s.ReloadBlocks(op); err == nil {
				updated = time.Now()
			} else {
				slog.Warn("blocklist refresh failed", "error", err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}
func (s *Service) Stats() model.Stats {
	v := model.Stats{StartedAt: s.started, DatabaseOK: s.dbOK.Load(), CrawlerEnabled: s.cfg.Crawler.Enabled, I2PEnabled: s.cfg.I2P.Enabled, Discovered: s.discovered.Load(), CacheHits: s.hits.Load(), Failed: s.failed.Load(), Imported: s.imported.Load(), Routes: s.cfg.Network.Routes}
	s.idx.mu.Lock()
	v.Known = len(s.idx.known.keys)
	v.Pending = len(s.idx.active) + len(s.idx.staged)
	s.idx.mu.Unlock()
	s.q.Stats(&v)
	v.Mode = s.cfg.Mode
	v.ProcessorEnabled = s.jobs != nil && !s.cfg.DisableJobs
	return v
}
func (s *Service) store(ctx context.Context, t model.Torrent) error {
	for _, key := range blockKeys(t) {
		if s.denied(key) {
			return model.ErrBlocked
		}
	}
	if s.cfg.Mode == "basic" {
		if t.Private {
			return errors.New("basic mode rejects private torrents")
		}
		t = t.Basic().Torrent()
	} else {
		discard, err := s.evaluate(ctx, &t, model.ReprocessOptions{})
		if err != nil {
			return err
		}
		if discard {
			return model.ErrBlocked
		}
		now := time.Now().UTC()
		t.FirstSeen = now
		t.LastSeen = now
	}
	s.idx.publish(t, false)
	err := s.q.Add(ctx, "meta", t)
	if err != nil {
		s.idx.mu.Lock()
		for _, k := range aliases(t) {
			delete(s.idx.staged, k)
		}
		s.idx.mu.Unlock()
	}
	return err
}
func (s *Service) Hooks(ctx context.Context, scope string) crawler.Hooks {
	source := "dht"
	var seeds <-chan string = s.seeds
	if scope == "i2p" {
		source = "i2p"
		seeds = nil
	}
	hooks := crawler.Hooks{
		Seeds: seeds,
		Requeue: func(hash, magnet string) bool {
			if scope != "i2p" {
				return false
			}
			s.idx.finish(scope+":"+hash, false)
			s.seedMu.Lock()
			defer s.seedMu.Unlock()
			select {
			case s.magnets <- magnet:
				return true
			default:
				return false
			}
		},
		Claim: func(hash string) bool {
			if s.denied(scope + ":" + hash) {
				return false
			}
			s.discovered.Add(1)
			ok, id := s.idx.claim(scope + ":" + hash)
			if !ok {
				s.hits.Add(1)
				if id != "" && s.cfg.Mode != "basic" {
					now := time.Now().UTC()
					if e := s.q.Add(ctx, "seen", model.Torrent{Scope: scope, ID: id, Source: source, FirstSeen: now, LastSeen: now}); e != nil {
						s.failed.Add(1)
					}
				}
			}
			return ok
		},
		Fail: func(hash string) { s.failed.Add(1); s.idx.finish(scope+":"+hash, ctx.Err() == nil) },
		Store: func(c context.Context, hash string, t model.Torrent) error {
			if t.Private {
				return errors.New("private torrent from network")
			}
			t.Scope = scope
			t.Source = source
			if err := s.store(c, t); err != nil {
				return err
			}
			s.idx.finish(scope+":"+hash, false)
			return nil
		},
		NeedScrape: func(hash string) bool { return !s.denied(scope+":"+hash) && s.idx.scrape(scope+":"+hash, true) != "" },
		Scrape: func(hash string, sd, lc uint32) {
			id := s.idx.scrape(scope+":"+hash, false)
			if id == "" {
				return
			}
			if e := s.q.Add(ctx, "health", model.Torrent{Scope: scope, ID: id, Source: source, LastSeen: time.Now().UTC(), Seeders: &sd, Leechers: &lc}); e != nil {
				s.failed.Add(1)
			}
		},
	}
	if s.cfg.Mode == "basic" {
		hooks.NeedScrape = nil
		hooks.Scrape = nil
	}
	return hooks
}

func normalizeHash(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) == 32 {
		b, e := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(s))
		if e == nil {
			s = hex.EncodeToString(b)
		}
	}
	if _, e := hex.DecodeString(s); e != nil || len(s) != 40 && len(s) != 64 {
		return "", errors.New("invalid info hash")
	}
	return s, nil
}
func magnet(m *model.Import) error {
	u, e := url.Parse(m.Magnet)
	if e != nil || u.Scheme != "magnet" || len(m.Magnet) > 32768 {
		return errors.New("invalid magnet")
	}
	q := u.Query()
	if m.Name == "" {
		m.Name = q.Get("dn")
	}
	for _, xt := range q["xt"] {
		xt = strings.ToLower(xt)
		if rest, ok := strings.CutPrefix(xt, "urn:btih:"); ok && (len(rest) == 40 || len(rest) == 32) {
			m.Hash = rest
			return nil
		}
		if rest, ok := strings.CutPrefix(xt, "urn:btmh:1220"); ok && len(rest) == 64 {
			m.Hash = rest
			return nil
		}
	}
	return errors.New("magnet requires btih or btmh")
}
func defaults(m *model.Import) error {
	if m.Scope == "" {
		m.Scope = "public"
	}
	if m.Scope != "public" && m.Scope != "i2p" {
		return errors.New("invalid scope")
	}
	if m.Source == "" {
		m.Source = "import"
	}
	if len(m.Source) > 128 || strings.ContainsRune(m.Source, 0) {
		return errors.New("invalid source")
	}
	return nil
}

func (s *Service) Import(ctx context.Context, m model.Import) error {
	if len(m.Torrent) == 0 {
		return s.ImportBatch(ctx, []model.Import{m})
	}
	if err := defaults(&m); err != nil {
		return err
	}
	var t model.Torrent
	var err error
	if s.cfg.Mode == "basic" {
		t, err = metainfo.ParseBasicTorrent(m.Torrent)
	} else {
		t, err = metainfo.ParseTorrent(m.Torrent, s.cfg.Crawler.SaveFilesThreshold)
	}
	if err != nil {
		return err
	}
	t.Source = m.Source
	t.Scope = m.Scope
	if err = s.store(ctx, t); err != nil {
		return err
	}
	s.imported.Add(1)
	return nil
}

func (s *Service) ImportBatch(ctx context.Context, items []model.Import) error {
	rows := make([]model.Torrent, 0, len(items))
	var public, i2p []string
	for _, m := range items {
		if len(m.Torrent) > 0 {
			return errors.New("binary import requires a single request")
		}
		if err := defaults(&m); err != nil {
			return err
		}
		if m.Magnet != "" {
			if e := magnet(&m); e != nil {
				return e
			}
		}
		hash, e := normalizeHash(m.Hash)
		if e != nil {
			return e
		}
		if s.denied(m.Scope + ":" + hash) {
			return model.ErrBlocked
		}
		if len(m.Name) > 4096 {
			return errors.New("import name too long")
		}
		if m.Index {
			row, err := s.indexImport(ctx, m, hash)
			if err != nil {
				return err
			}
			rows = append(rows, row)
			continue
		}
		if s.cfg.Mode == "basic" {
			if m.Private || (m.Scope == "public" && !s.cfg.Crawler.Enabled) || (m.Scope == "i2p" && !s.cfg.I2P.Enabled) {
				return errors.New("basic mode requires a torrent file or enabled lookup")
			}
		} else {
			rows = append(rows, model.Torrent{Scope: m.Scope, ID: hash, Name: m.Name, TotalSize: m.TotalSize, Private: m.Private, Source: m.Source, LastSeen: time.Now().UTC(), Hint: m.Hint})
		}
		if !m.Private {
			if m.Scope == "public" && s.cfg.Crawler.Enabled {
				public = append(public, hash)
			} else if m.Scope == "i2p" && s.cfg.I2P.Enabled {
				seed := m.Magnet
				if seed == "" {
					seed = hash
				}
				i2p = append(i2p, seed)
			}
		}
	}
	// Reserve channel slots before committing the hints. All producers,
	// including SAM recovery, take seedMu. Consumers can only free slots.
	s.seedMu.Lock()
	defer s.seedMu.Unlock()
	if len(public) > cap(s.seeds) || len(i2p) > cap(s.magnets) {
		return errors.New("import group larger than seed queue")
	}
	if len(public) > cap(s.seeds)-len(s.seeds) || len(i2p) > cap(s.magnets)-len(s.magnets) {
		return model.ErrBusy
	}
	if e := s.q.AddHints(ctx, rows); e != nil {
		return e
	}
	for _, h := range public {
		s.seeds <- h
	}
	for _, m := range i2p {
		s.magnets <- m
	}
	s.imported.Add(uint64(len(items)))
	return nil
}
