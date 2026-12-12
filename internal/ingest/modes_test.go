package ingest

import (
	"context"
	"errors"
	"magnetharvester/internal/config"
	"magnetharvester/internal/model"
	"strings"
	"testing"
	"time"
)

func TestBasicIgnoresAllOtherData(t *testing.T) {
	c := config.Defaults()
	c.Mode = "basic"
	c.Classifier.RulesFile = "missing-file.yml"
	c.Writer.WAL.Directory = testWALDir(t)
	db := &fakeDB{data: map[string][]model.Torrent{}}
	s, e := Open(c, db)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	hooks := s.Hooks(ctx, "public")
	h := strings.Repeat("33", 20)
	if hooks.NeedScrape != nil || hooks.Scrape != nil || !hooks.Claim(h) {
		t.Fatal("scrape enabled or claim failed")
	}
	row := model.Torrent{Name: "Title", ID: strings.Repeat("98", 32), V1: h, TotalSize: 101, Category: "software", FileCount: 2, Tags: []string{"secret"}, Files: []model.File{{Path: "sensitive"}}}
	if err := hooks.Store(ctx, h, row); err != nil {
		t.Fatal(err)
	}
	if hooks.Claim(h) {
		t.Fatal("duplicate claim")
	}
	if e = s.Import(ctx, model.Import{Hash: h, Name: "hint"}); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if len(db.data) != 1 || len(db.data["meta"]) != 1 {
		t.Fatal(db.data)
	}
	got := db.data["meta"][0]
	if got.ID != h || got.Source != "" || got.FileCount != 0 || got.Category != "" || !got.FirstSeen.IsZero() || len(got.Tags) > 0 || len(got.Files) > 0 || got.Name != row.Name || got.TotalSize != 101 {
		t.Fatal(got)
	}
}

type editDB struct {
	*fakeDB
	current model.Torrent
}

func (db *editDB) Search(ctx context.Context, q model.Search) (model.Result, error) {
	if q.Scope != db.current.Scope {
		return model.Result{}, nil
	}
	return model.Result{Items: []model.Torrent{db.current}}, nil
}
func (db *editDB) Insert(ctx context.Context, k string, r []model.Torrent) error {
	if k == "edit" {
		db.current = r[0]
		return nil
	}
	return db.fakeDB.Insert(ctx, k, r)
}
func (db *editDB) Blocked(ctx context.Context) ([]model.Torrent, error) {
	if db.current.Blocked {
		return []model.Torrent{db.current}, nil
	}
	return nil, nil
}

type enrichFunc func(context.Context, model.Media) (model.Media, error)

func (f enrichFunc) Enrich(ctx context.Context, m model.Media) (model.Media, error) { return f(ctx, m) }
func TestEditStateAndEnrichment(t *testing.T) {
	ctx := context.Background()
	c := config.Defaults()
	c.Writer.WAL.Directory = testWALDir(t)
	id := strings.Repeat("ab", 32)
	v1 := strings.Repeat("cd", 20)
	db := &editDB{fakeDB: &fakeDB{data: map[string][]model.Torrent{}}, current: model.Torrent{ID: id, V1: v1, V2: id, Scope: "public", Category: "video", BaseCategory: "video", Name: "Example.S02E04.1080p.WEB-DL.mkv"}}
	s, err := Open(c, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	if e := s.ReloadBlocks(ctx); e != nil {
		t.Fatal(e)
	}
	apply := func(action string) {
		t.Helper()
		prev := db.current.Revision
		n, err := s.Manage(ctx, model.Change{IDs: []string{id, id}, Action: action, Category: "book", ContentType: "ebook", Tags: []string{"收藏", "收藏"}})
		if err != nil || n != 1 || db.current.Revision <= prev {
			t.Fatal(n, err, db.current)
		}
	}
	apply("add_tags")
	apply("classify")
	if db.current.Category != "book" || db.current.ContentType != "ebook" || len(db.current.Tags) != 1 {
		t.Fatal(db.current)
	}
	apply("reclassify")
	if db.current.ContentType != "tv_show" || db.current.Episode != 4 || db.current.Category != "video" || len(db.current.Tags) != 1 {
		t.Fatal(db.current)
	}
	apply("block")
	for _, h := range []string{v1, id, id[:40]} {
		if s.Hooks(ctx, "public").Claim(h) || !errors.Is(s.Import(ctx, model.Import{Hash: h}), model.ErrBlocked) {
			t.Fatal("blocked hash accepted")
		}
	}
	if !s.Hooks(ctx, "i2p").Claim(v1) {
		t.Fatal("block leaked across networks")
	}
	apply("restore")
	if !s.Hooks(ctx, "public").Claim(v1) {
		t.Fatal("not restored")
	}
	slow := enrichFunc(func(ctx context.Context, m model.Media) (model.Media, error) {
		apply("remove_tags")
		m.TMDBID = 111
		return m, nil
	})
	if _, e := s.enrichBatch(ctx, slow, ""); e != nil || db.current.TMDBID != 0 || len(db.current.Tags) != 0 {
		t.Fatal("stale enrichment", e, db.current)
	}
	ok := enrichFunc(func(ctx context.Context, m model.Media) (model.Media, error) { m.TMDBID = 222; return m, nil })
	if _, e := s.enrichBatch(ctx, ok, ""); e != nil || db.current.TMDBID != 222 || db.current.EnrichedAt > uint64(time.Now().Unix()) {
		t.Fatal(db.current, e)
	}
	db.current.Private = true
	if _, e := s.enrichBatch(ctx, enrichFunc(func(context.Context, model.Media) (model.Media, error) {
		t.Fatal("private lookup")
		return model.Media{}, nil
	}), ""); e != nil {
		t.Fatal(e)
	}
}
