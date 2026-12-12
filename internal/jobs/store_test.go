package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"magnetharvester/internal/model"
)

func TestResumeAndMetrics(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	job, err := s.Enqueue(ctx, model.BatchOptions{Scope: "public", BatchSize: 2, ChunkSize: 3})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	err = s.Run(ctx, func(ctx context.Context, q model.BatchOptions, created time.Time, cursor string, limit int) (string, int, bool, error) {
		calls++
		if calls == 1 && cursor == "" && limit == 2 {
			return "b", 2, false, nil
		}
		if calls != 2 || cursor != "b" || limit != 1 {
			t.Fatalf("chunk budget %v %v %v", calls, cursor, limit)
		}
		cancel()
		return "", 0, false, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || s.Close() != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	parent := context.Background()
	ctx2, stop := context.WithTimeout(parent, 5*time.Second)
	defer stop()
	j, _, e := s.claim(time.Now().UTC())
	if e != nil || j.Cursor != "b" || j.ID != job.ID || j.Processed != 2 {
		t.Fatal(j, e)
	}
	if n, e := s.PurgeJobs(ctx2, model.JobFilter{}); e != nil || n != 0 {
		t.Fatal("purged running job", n, e)
	}
	if e = s.finish(j, false, errors.New("sensitive URL"), time.Now().UTC(), false); e != nil {
		t.Fatal(e)
	}
	p, e := s.Jobs(parent, model.JobQuery{JobFilter: model.JobFilter{Statuses: []string{"retry"}}})
	if e != nil || p.Total != 1 || p.Items[0].Retries != 1 || p.Items[0].Error == "sensitive URL" {
		t.Fatal(p, e)
	}
	err = s.Run(ctx2, func(ctx context.Context, q model.BatchOptions, created time.Time, cursor string, limit int) (string, int, bool, error) {
		if cursor != "b" {
			t.Fatal("resumed at", cursor)
		}
		stop()
		return "d", 2, true, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	p, e = s.Jobs(parent, model.JobQuery{})
	if e != nil || p.Total != 1 || p.Items[0].Processed != 4 || p.Items[0].Status != "processed" || p.Items[0].Error != "" {
		t.Fatal(p, e)
	}
	b, e := s.QueueMetrics(parent, model.MetricQuery{BucketDuration: "minute"})
	if e != nil || len(b) != 1 || b[0].Count != 1 || b[0].Latency == nil || b[0].RanAtBucket == nil {
		t.Fatal(b, e)
	}
}
func TestFiltersAndPurge(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	for i := range 4 {
		if _, e = s.Enqueue(ctx, model.BatchOptions{APIsDisabled: i%2 == 1}); e != nil {
			t.Fatal(e)
		}
	}
	j, _, e := s.claim(time.Now().UTC())
	if e != nil || j.Priority != 4 {
		t.Fatal(j, e)
	}
	if e = s.finish(j, false, model.ErrInvalid, time.Now().UTC(), false); e != nil {
		t.Fatal(e)
	}
	p, e := s.Jobs(ctx, model.JobQuery{OrderBy: []model.JobOrder{{Field: "priority"}}, Limit: 2})
	if e != nil || p.Total != 4 || !p.HasMore || len(p.Items) != 2 || p.Items[1].Priority != 4 || len(p.Facets["status"]) != 2 {
		t.Fatal(p, e)
	}
	if n, e := s.PurgeJobs(ctx, model.JobFilter{Statuses: []string{"failed"}}); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if _, e = s.Enqueue(ctx, model.BatchOptions{Purge: true, BatchSize: 501}); !errors.Is(e, model.ErrInvalid) {
		t.Fatal(e)
	}
	if j, e := s.Jobs(ctx, model.JobQuery{}); e != nil || j.Total != 3 {
		t.Fatal("bad purge", j, e)
	}
	if _, e = s.Enqueue(ctx, model.BatchOptions{Purge: true}); e != nil {
		t.Fatal(e)
	}
	if n, e := s.PurgeJobs(ctx, model.JobFilter{}); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	for i, f := range []model.JobQuery{{Offset: -1}, {Limit: 101}, {OrderBy: []model.JobOrder{{Field: "invalid"}}}, {JobFilter: model.JobFilter{Statuses: []string{"all"}}}} {
		if _, err := s.Jobs(ctx, f); !errors.Is(err, model.ErrInvalid) {
			t.Fatal(fmt.Sprint("bad query ", i))
		}
	}
}
