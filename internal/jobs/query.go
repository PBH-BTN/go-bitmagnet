package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"magnetharvester/internal/model"
	"slices"
	"time"
)

func matches(f model.JobFilter, j model.Job) bool {
	return (len(f.Queues) == 0 || slices.Contains(f.Queues, j.Queue)) && (len(f.Statuses) == 0 || slices.Contains(f.Statuses, j.Status))
}
func (s *Store) read(ctx context.Context, f model.JobFilter, accept func(model.Job)) error {
	if !f.Valid() {
		return model.ErrInvalid
	}
	s.mu.Lock()
	active := s.running
	tx, err := s.db.Begin(false)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, key := range [][]byte{pending, history} {
		if e := tx.Bucket(key).ForEach(func(_, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var j model.Job
			if err := json.Unmarshal(v, &j); err != nil {
				return err
			}
			if matches(f, j) {
				j.Running = j.ID == active
				accept(j)
			}
			return nil
		}); e != nil {
			return e
		}
	}
	return nil
}
func ran(j model.Job) time.Time {
	if j.RanAt != nil {
		return *j.RanAt
	}
	return time.Time{}
}
func (s *Store) Jobs(ctx context.Context, q model.JobQuery) (model.JobPage, error) {
	out := model.JobPage{Items: []model.Job{}, Facets: map[string][]model.Bucket{"queue": {}, "status": {}}}
	if q.Limit == 0 {
		q.Limit = 25
	}
	if q.Limit < 1 || q.Limit > 100 || q.Offset < 0 || q.Offset > 100000 || len(q.OrderBy) > 3 {
		return out, model.ErrInvalid
	}
	if len(q.OrderBy) == 0 {
		q.OrderBy = []model.JobOrder{{Field: "created_at", Descending: true}}
	}
	for _, o := range q.OrderBy {
		switch o.Field {
		case "created_at", "ran_at", "priority":
		default:
			return out, model.ErrInvalid
		}
	}
	counts := map[string]map[string]uint64{"queue": {}, "status": {}}
	err := s.read(ctx, q.JobFilter, func(j model.Job) {
		out.Items = append(out.Items, j)
		counts["queue"][j.Queue]++
		counts["status"][j.Status]++
	})
	if err != nil {
		return out, err
	}
	for key, m := range counts {
		for value, n := range m {
			out.Facets[key] = append(out.Facets[key], model.Bucket{Value: value, Count: n})
		}
		slices.SortFunc(out.Facets[key], func(a, b model.Bucket) int { return cmp.Compare(a.Value, b.Value) })
	}
	slices.SortFunc(out.Items, func(a, b model.Job) int {
		for _, o := range q.OrderBy {
			var n int
			switch o.Field {
			case "created_at":
				n = a.CreatedAt.Compare(b.CreatedAt)
			case "ran_at":
				n = ran(a).Compare(ran(b))
			case "priority":
				n = cmp.Compare(a.Priority, b.Priority)
			}
			if o.Descending {
				n = -n
			}
			if n != 0 {
				return n
			}
		}
		return cmp.Compare(b.ID, a.ID)
	})
	out.Total = len(out.Items)
	out.HasMore = out.Total > q.Offset+q.Limit
	out.Items = out.Items[min(q.Offset, out.Total):min(out.Total, q.Offset+q.Limit)]
	return out, nil
}

func (s *Store) QueueMetrics(ctx context.Context, q model.MetricQuery) ([]model.QueueBucket, error) {
	step, err := q.Normalize()
	if err != nil {
		return nil, err
	}
	type group struct {
		queue, status string
		created, ran  time.Time
	}
	m := map[group]*model.QueueBucket{}
	err = s.read(ctx, q.JobFilter, func(j model.Job) {
		at := j.CreatedAt
		if j.RanAt != nil {
			at = *j.RanAt
		}
		if at.Before(q.StartTime) || at.After(q.EndTime) {
			return
		}
		key := group{j.Queue, j.Status, j.CreatedAt.Truncate(step), ran(j).Truncate(step)}
		b := m[key]
		if b == nil {
			b = &model.QueueBucket{Queue: key.queue, Status: key.status, CreatedAtBucket: key.created}
			if j.RanAt != nil {
				b.RanAtBucket = &key.ran
				b.Latency = new(time.Duration)
			}
			m[key] = b
		}
		b.Count++
		if b.Latency != nil {
			*b.Latency += max(0, j.RanAt.Sub(j.RunAfter))
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]model.QueueBucket, 0, len(m))
	for _, b := range m {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b model.QueueBucket) int {
		if n := a.CreatedAtBucket.Compare(b.CreatedAtBucket); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Status, b.Status); n != 0 {
			return n
		}
		if a.RanAtBucket != nil && b.RanAtBucket != nil {
			return a.RanAtBucket.Compare(*b.RanAtBucket)
		}
		return 0
	})
	return out, nil
}
