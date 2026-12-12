package ingest

import (
	"context"
	"errors"
	"fmt"
	"magnetharvester/internal/config"
	"magnetharvester/internal/model"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testWALDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// A mapped outbox can leave the directory briefly delete-pending on
	// Windows. The Go tempdir cleanup retries sharing errors but not ENOTEMPTY.
	if runtime.GOOS == "windows" {
		t.Cleanup(func() {
			for delay := time.Millisecond; delay <= 128*time.Millisecond; delay *= 2 {
				if err := os.RemoveAll(dir); err == nil {
					return
				}
				time.Sleep(delay)
			}
			// t.TempDir still owns the final cleanup and error report.
		})
	}
	return dir
}

func TestGroupedImportAtomicAndDeduplicated(t *testing.T) {
	cfg := config.Defaults()
	cfg.Writer.WAL.Directory = testWALDir(t)
	cfg.Writer.FlushMS = 180000
	cfg.Writer.BatchSize = 1000
	cfg.Crawler.Enabled = false
	db := &fakeDB{data: map[string][]model.Torrent{}}
	ctx := context.Background()
	s, err := Open(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	var group []model.Import
	for i := range 1000 {
		row := model.Import{Hash: fmt.Sprintf("%040x", i)}
		group = append(group, row)
		if i < 100 {
			group = append(group, row)
		}
	}
	bad := append(group[:2:2], model.Import{Hash: "invalid"})
	if e := s.ImportBatch(ctx, bad); e == nil || s.Stats().Buffered != 0 {
		t.Fatal("group with bad line was partially committed")
	}
	for len(group) > 0 {
		n := min(len(group), 256)
		if e := s.ImportBatch(ctx, group[:n]); e != nil {
			t.Fatal(e)
		}
		group = group[n:]
	}
	if err = s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if s.imported.Load() != 1100 || len(db.data["hint"]) != 1000 {
		t.Fatal("duplicate hints did not collapse")
	}
}

func TestFullQueueDoesNotAcceptPartialGroup(t *testing.T) {
	cfg := config.Defaults()
	cfg.Cache.Pending = 2
	cfg.Writer.WAL.Directory = testWALDir(t)
	db := &fakeDB{data: map[string][]model.Torrent{}}
	ctx := context.Background()
	s, e := Open(cfg, db)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(ctx)
	a := model.Import{Hash: strings.Repeat("a", 40)}
	b := model.Import{Hash: strings.Repeat("b", 40)}
	if err := s.Import(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportBatch(ctx, []model.Import{a, b}); !errors.Is(err, model.ErrBusy) {
		t.Fatal(err)
	}
	if len(s.seeds) != 1 || s.Stats().Imported != 1 {
		t.Fatal("partial enqueue despite backpressure")
	}
}

type fakeDB struct {
	Catalog
	mu   sync.Mutex
	data map[string][]model.Torrent
}

func (f *fakeDB) Insert(_ context.Context, k string, r []model.Torrent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[k] = append(f.data[k], r...)
	return nil
}
func TestIndexScopeAndSnapshot(t *testing.T) {
	cfg := config.Defaults()
	cfg.Writer.WAL.Directory = testWALDir(t)
	db := &fakeDB{data: map[string][]model.Torrent{}}
	ctx := context.Background()
	hash := strings.Repeat("ab", 20)
	id := strings.Repeat("cd", 32)
	s, err := Open(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	hooks := s.Hooks(ctx, "public")
	if !hooks.Claim(hash) || hooks.Claim(hash) {
		t.Fatal("duplicate claim")
	}
	torrent := model.Torrent{ID: id, V1: hash, V2: id, Name: "two", FileCount: 2, Files: []model.File{{Path: "one"}, {Path: "two"}}}
	if err = hooks.Store(ctx, hash, torrent); err != nil {
		t.Fatal(err)
	}
	if hooks.Claim(hash) || hooks.Claim(id) || hooks.Claim(id[:40]) {
		t.Fatal("claim before ack")
	}
	hooks.Scrape(hash, 2, 3)
	if err = s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if len(db.data["meta"]) != 1 || len(db.data["seen"]) != 1 || len(db.data["health"]) != 1 {
		t.Fatal(db.data)
	}
	s, err = Open(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	hooks = s.Hooks(ctx, "public")
	if hooks.Claim(hash) || hooks.NeedScrape(hash) || !s.Hooks(ctx, "i2p").Claim(hash) {
		t.Fatal("scope leakage or cache miss")
	}
}
func TestSeedRouting(t *testing.T) {
	cfg := config.Defaults()
	cfg.Writer.WAL.Directory = testWALDir(t)
	cfg.I2P.Enabled = true
	db := &fakeDB{data: map[string][]model.Torrent{}}
	ctx := context.Background()
	s, e := Open(cfg, db)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(ctx)
	hash := strings.Repeat("ab", 20)
	m := model.Import{Scope: "i2p", Magnet: "magnet:?xt=urn:btih:" + hash}
	if err := s.Import(ctx, m); err != nil {
		t.Fatal(err)
	}
	select {
	case x := <-s.I2PMagnets():
		if x != m.Magnet {
			t.Fatal(x)
		}
	case <-time.After(time.Second):
		t.Fatal("no I2P seed")
	}
	m.Scope = "public"
	m.Private = true
	if err := s.Import(ctx, m); err != nil {
		t.Fatal(err)
	}
	if len(s.seeds) != 0 {
		t.Fatal("leaked private or i2p hash to public seeds")
	}
	m.Private = false
	if err := s.Import(ctx, m); err != nil {
		t.Fatal(err)
	}
	if len(s.seeds) != 1 || <-s.seeds != hash {
		t.Fatal("public hint not received")
	}
}
func TestTruncationAndEviction(t *testing.T) {
	c := config.Defaults()
	c.Cache.Known = 1
	c.Crawler.SaveFilesThreshold = 2
	idx := newIndex(c, "")
	a := model.Torrent{ID: "a", Scope: "public", V1: "1", FileCount: 3, Files: make([]model.File, 2)}
	idx.publish(a, true)
	if claim, _ := idx.claim("public:1"); claim {
		t.Fatal("unnecessary fetch")
	}
	idx.cfg.Crawler.SaveFilesThreshold = 3
	if claim, _ := idx.claim("public:1"); !claim {
		t.Fatal("missing upgrade")
	}
	idx.finish("public:1", false)
	a.V1 = "2"
	idx.publish(a, true)
	if len(idx.known.keys) != 1 || idx.known.keys["public:2"] == nil {
		t.Fatal("LRU eviction failed")
	}
}
