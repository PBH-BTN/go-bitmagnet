package writer

import (
	"context"
	"magnetharvester/internal/model"
	"testing"
	"time"
)

func TestRemovePending(t *testing.T) {
	ctx := context.Background()
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	c.FlushMS = 120000
	rows := make(chan model.Torrent, 10)
	q := queue(t, c, sinkFunc(func(_ context.Context, k string, r []model.Torrent) error {
		for _, v := range r {
			rows <- v
		}
		return nil
	}))
	a := model.Torrent{Scope: "public", ID: "A", V1: "a", V2: "A", Source: "dht", EnrichedAt: 1 << 62}
	b := a
	b.Scope = "i2p"
	for _, r := range []model.Torrent{a, b} {
		if e := q.Add(ctx, "meta", r); e != nil {
			t.Fatal(e)
		}
		if e := q.AddHints(ctx, []model.Torrent{{Scope: r.Scope, ID: r.V1, Source: "admin"}, {Scope: r.Scope, ID: r.V2, Source: "dht"}}); e != nil {
			t.Fatal(e)
		}
	}
	if e := q.Remove(ctx, []model.Torrent{a}, func() error {
		var v model.Stats
		q.Stats(&v)
		if v.Buffered != 4 || v.WALBytes <= 0 {
			t.Fatal(v)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e := q.Close(ctx); e != nil {
		t.Fatal(e)
	}
	close(rows)
	if len(rows) != 4 {
		t.Fatal(len(rows))
	}
	preserved := false
	for r := range rows {
		if r.Scope != "i2p" {
			t.Fatal("replayed deleted item", r)
		}
		if r.EnrichedAt == b.EnrichedAt {
			preserved = true
		}
	}
	if !preserved {
		t.Fatal("lost enrichment setting")
	}
}
func TestRemoveWaitsForSend(t *testing.T) {
	ctx := context.Background()
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	c.BatchSize = 1
	start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	q := queue(t, c, sinkFunc(func(_ context.Context, k string, r []model.Torrent) error {
		if k == "meta" {
			close(start)
			<-release
		}
		return nil
	}))
	a := model.Torrent{ID: "A", Scope: "public"}
	if e := q.Add(ctx, "meta", a); e != nil {
		t.Fatal(e)
	}
	select {
	case <-start:
	case <-time.After(3 * time.Second):
		t.Fatal("send not started")
	}
	go func() {
		if e := q.Remove(ctx, []model.Torrent{a}, func() error { close(done); return nil }); e != nil {
			t.Error(e)
		}
	}()
	select {
	case <-done:
		t.Fatal("delete overtook pending insert")
	case <-time.After(10 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("delete stuck")
	}
	if e := q.Close(ctx); e != nil {
		t.Fatal(e)
	}
}
