// Package jobs stores administration work beside the outbox. Work is resumed
// by keyset cursor and no database call is made while a local transaction is held.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	"magnetharvester/internal/model"
)

const QueueName = "process_torrent_batch"
const maxActive = 512
const maxHistory = 10000

var pending = []byte("pending")
var history = []byte("history")

type checkpoint struct {
	model.Job
	Cursor string
}
type Store struct {
	db      *bolt.DB
	wake    chan struct{}
	mu      sync.Mutex
	running string
}

func Open(path string) (*Store, error) {
	db, e := bolt.Open(filepath.Join(path, "jobs.db"), 0600, &bolt.Options{Timeout: time.Second})
	if e != nil {
		return nil, e
	}
	e = db.Update(func(tx *bolt.Tx) error {
		for _, key := range [][]byte{pending, history} {
			if _, e := tx.CreateBucketIfNotExists(key); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Store{db: db, wake: make(chan struct{}, 1)}, nil
}
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	return s.db.Close()
}
func write(b *bolt.Bucket, j checkpoint) error {
	data, e := json.Marshal(j)
	if e != nil {
		return e
	}
	return b.Put([]byte(j.ID), data)
}
func (s *Store) Enqueue(ctx context.Context, opts model.BatchOptions) (model.Job, error) {
	var j model.Job
	if opts.Normalize() != nil {
		return j, model.ErrInvalid
	}
	payload, e := json.Marshal(opts)
	if e != nil {
		return j, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if opts.Purge {
			if _, err := remove(ctx, tx, model.JobFilter{}, s.running); err != nil {
				return err
			}
		}
		b := tx.Bucket(pending)
		if b.Stats().KeyN >= maxActive {
			return model.ErrBusy
		}
		seq, err := b.NextSequence()
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		j = model.Job{ID: fmt.Sprintf("%016x", seq), Queue: QueueName, Status: "pending", Priority: 10, Payload: string(payload), MaxRetries: 2, CreatedAt: now, RunAfter: now}
		if opts.APIsDisabled {
			j.Priority = 4
		}
		return write(b, checkpoint{Job: j})
	})
	if e == nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return j, e
}

func remove(ctx context.Context, tx *bolt.Tx, q model.JobFilter, running string) (int, error) {
	n := 0
	for _, key := range [][]byte{pending, history} {
		b := tx.Bucket(key)
		var ids []string
		err := b.ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if string(k) == running {
				return nil
			}
			var j model.Job
			if err := json.Unmarshal(v, &j); err != nil {
				return err
			}
			if matches(q, j) {
				ids = append(ids, j.ID)
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
		for _, id := range ids {
			if err := b.Delete([]byte(id)); err != nil {
				return 0, err
			}
			n++
		}
	}
	return n, nil
}
func (s *Store) PurgeJobs(ctx context.Context, q model.JobFilter) (int, error) {
	if !q.Valid() {
		return 0, model.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	err := s.db.Update(func(tx *bolt.Tx) error {
		var e error
		n, e = remove(ctx, tx, q, s.running)
		return e
	})
	return n, err
}

// The running lease lives only in memory. After a crash a pending job is
// eligible immediately. Committed chunks are skipped on recovery.
func (s *Store) claim(now time.Time) (checkpoint, time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var j checkpoint
	if s.running != "" {
		return j, time.Second, nil
	}
	var next time.Time
	e := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(pending).ForEach(func(_, v []byte) error {
			var candidate checkpoint
			if e := json.Unmarshal(v, &candidate); e != nil {
				return e
			}
			if candidate.RunAfter.After(now) {
				if next.IsZero() || candidate.RunAfter.Before(next) {
					next = candidate.RunAfter
				}
			} else if j.ID == "" || candidate.Priority < j.Priority || candidate.Priority == j.Priority && candidate.RunAfter.Before(j.RunAfter) {
				j = candidate
			}
			return nil
		})
	})
	if e != nil {
		return checkpoint{}, 0, e
	}
	s.running = j.ID
	if j.ID != "" {
		return j, 0, nil
	}
	if next.IsZero() {
		return j, -1, nil
	}
	return j, next.Sub(now), nil
}

func (s *Store) finish(j checkpoint, done bool, err error, ran time.Time, stopping bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { s.running = "" }()
	if s.running != j.ID {
		return errors.New("job lease mismatch")
	}
	if stopping && err != nil {
		return nil
	}
	j.RanAt = &ran
	j.Error = ""
	switch {
	case err != nil:
		j.Error = "处理失败，请检查分类规则、数据库连接和服务日志"
		if j.Retries >= j.MaxRetries || errors.Is(err, model.ErrInvalid) {
			j.Status = "failed"
		} else {
			j.Retries++
			j.Status = "retry"
			j.RunAfter = time.Now().UTC().Add(time.Second << (j.Retries - 1))
		}
	case done:
		j.Status = "processed"
	default:
		j.Status = "pending"
		j.RunAfter = time.Now().UTC()
		j.RanAt = nil
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pending)
		if j.Status == "pending" || j.Status == "retry" {
			return write(b, j)
		}
		if e := b.Delete([]byte(j.ID)); e != nil {
			return e
		}
		h := tx.Bucket(history)
		if h.Stats().KeyN >= maxHistory {
			k, _ := h.Cursor().First()
			if e := h.Delete(k); e != nil {
				return e
			}
		}
		return write(h, j)
	})
}

// Process executes at most one batch and returns the last committed ID.
type Process func(context.Context, model.BatchOptions, time.Time, string, int) (cursor string, processed int, done bool, err error)

func (s *Store) Run(ctx context.Context, process Process) error {
	for ctx.Err() == nil {
		j, d, e := s.claim(time.Now().UTC())
		if e != nil {
			return e
		}
		if j.ID == "" {
			var timer <-chan time.Time
			if d >= 0 {
				timer = time.After(d)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.wake:
			case <-timer:
			}
			continue
		}
		ran := time.Now().UTC()
		var opts model.BatchOptions
		done := false
		if json.Unmarshal([]byte(j.Payload), &opts) != nil || opts.Normalize() != nil {
			e = model.ErrInvalid
		}
		for remaining := opts.ChunkSize; e == nil && !done && remaining > 0; {
			limit := min(remaining, opts.BatchSize)
			cursor, n, end, err := process(ctx, opts, j.CreatedAt, j.Cursor, limit)
			if err != nil {
				e = err
				break
			}
			if n < 0 || n > limit || !end && (n == 0 || cursor <= j.Cursor) {
				e = model.ErrInvalid
				break
			}
			remaining -= n
			j.Cursor = cursor
			j.Processed += n
			done = end
			if !done && remaining > 0 {
				if err := s.db.Update(func(tx *bolt.Tx) error { return write(tx.Bucket(pending), j) }); err != nil {
					e = err
					break
				}
			}
			if ctx.Err() != nil {
				break
			}
		}
		if e != nil && ctx.Err() == nil {
			slog.Warn("reprocessing batch failed", "job", j.ID, "attempt", j.Retries+1, "error", e)
		}
		if err := s.finish(j, done, e, ran, ctx.Err() != nil); err != nil {
			return err
		}
	}
	return ctx.Err()
}
