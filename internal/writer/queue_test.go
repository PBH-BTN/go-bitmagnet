package writer

import (
	"context"
	"errors"
	"magnetharvester/internal/model"
	"testing"
	"time"
)

type sinkFunc func(context.Context, string, []model.Torrent) error

func (f sinkFunc) Insert(ctx context.Context, k string, r []model.Torrent) error { return f(ctx, k, r) }
func queue(t *testing.T, c Config, s Sink) *Queue {
	t.Helper()
	q, e := Open(c, s, 100, 100, nil)
	if e != nil {
		t.Fatal(e)
	}
	return q
}
func add(t *testing.T, q *Queue, id string, ts int64) {
	t.Helper()
	err := q.Add(context.Background(), "seen", model.Torrent{ID: id, Source: "dht", Scope: "public", FirstSeen: time.Unix(ts, 0), LastSeen: time.Unix(ts, 0)})
	if err != nil {
		t.Fatal(err)
	}
}
func TestBatch(t *testing.T) {
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	c.Activity = Threshold{2, 60000}
	sent := make(chan []model.Torrent, 4)
	q := queue(t, c, sinkFunc(func(ctx context.Context, k string, r []model.Torrent) error { sent <- r; return nil }))
	defer q.Close(context.Background())
	add(t, q, "A", 100)
	add(t, q, "A", 99)
	select {
	case <-sent:
		t.Fatal("counted duplicate")
	case <-time.After(20 * time.Millisecond):
	}
	add(t, q, "B", 101)
	select {
	case r := <-sent:
		if len(r) != 2 || r[0].FirstSeen.Unix() != 99 || r[0].LastSeen.Unix() != 100 {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("count flush timed out")
	}
}

func TestInterval(t *testing.T) {
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	c.Activity = Threshold{50, 50}
	sent := make(chan []model.Torrent, 1)
	q := queue(t, c, sinkFunc(func(ctx context.Context, k string, r []model.Torrent) error { sent <- r; return nil }))
	defer q.Close(context.Background())
	add(t, q, "C", 200)
	select {
	case r := <-sent:
		if len(r) != 1 || r[0].ID != "C" {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("timed flush timed out")
	}
}
func TestConcurrentRefresh(t *testing.T) {
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	c.Activity.BatchSize = 1
	gate := make(chan struct{})
	arrivals := make(chan int64, 3)
	q := queue(t, c, sinkFunc(func(ctx context.Context, k string, r []model.Torrent) error {
		arrivals <- r[0].LastSeen.Unix()
		<-gate
		return nil
	}))
	add(t, q, "A", 100)
	select {
	case <-arrivals:
	case <-time.After(time.Second):
		t.Fatal("no initial send")
	}
	add(t, q, "A", 102)
	close(gate)
	select {
	case v := <-arrivals:
		if v != 102 {
			t.Fatal(v)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent update lost")
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestReplayAndDrain(t *testing.T) {
	c := DefaultConfig()
	c.WAL.Directory = t.TempDir()
	q := queue(t, c, sinkFunc(func(context.Context, string, []model.Torrent) error { return errors.New("offline") }))
	add(t, q, "A", 100)
	add(t, q, "A", 102)
	if e := q.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	var got []model.Torrent
	q = queue(t, c, sinkFunc(func(ctx context.Context, k string, r []model.Torrent) error { got = append(got, r...); return nil }))
	if e := q.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if len(got) != 1 || got[0].LastSeen.Unix() != 102 || got[0].FirstSeen.Unix() != 100 {
		t.Fatal(got)
	}
}
