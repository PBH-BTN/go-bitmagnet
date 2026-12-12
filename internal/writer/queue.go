// Package writer coalesces durable, idempotent writes. bbolt is the local
// outbox. No network operation is performed while a transaction is open.
package writer

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
	"magnetharvester/internal/model"
)

type Sink interface {
	Insert(context.Context, string, []model.Torrent) error
}

// Internal classification state must survive an outbox restart without
// exposing the scheduler timestamp in public search responses.
type pendingRow struct {
	model.Torrent
	Enriched uint64 `json:"_enriched,omitempty"`
}

func decodeRow(data []byte, t *model.Torrent) error {
	var row pendingRow
	if err := json.Unmarshal(data, &row); err != nil {
		return err
	}
	*t = row.Torrent
	t.EnrichedAt = row.Enriched
	return nil
}

type Threshold struct {
	BatchSize int `yaml:"batch_size"`
	FlushMS   int `yaml:"flush_interval_ms"`
}
type WAL struct {
	Directory  string `yaml:"directory"`
	MaxMB      int64  `yaml:"max_size_mb"`
	RetryMS    int    `yaml:"retry_interval_ms"`
	MaxRetryMS int    `yaml:"max_retry_interval_ms"`
}
type Config struct {
	Basic         bool `yaml:"-"`
	Threshold     `yaml:",inline"`
	Activity      Threshold `yaml:"activity"`
	MaxBatchBytes int       `yaml:"max_batch_bytes"`
	BufferBytes   int       `yaml:"buffer_bytes"`
	Workers       int       `yaml:"workers"`
	WAL           WAL       `yaml:"wal"`
}

func DefaultConfig() Config {
	return Config{Threshold: Threshold{10000, 5000}, Activity: Threshold{50000, 60000}, MaxBatchBytes: 32 << 20, BufferBytes: 128 << 20, Workers: 2, WAL: WAL{"./data/wal", 4096, 1000, 60000}}
}
func (c Config) Validate() error {
	for _, v := range []Threshold{c.Threshold, c.Activity} {
		if v.BatchSize < 1 || v.BatchSize > 1_000_000 || v.FlushMS < 1 || v.FlushMS > 86400000 {
			return errors.New("invalid writer batch size or interval")
		}
	}
	if c.Workers < 1 || c.Workers > 16 || c.MaxBatchBytes < 1024 || c.MaxBatchBytes > c.BufferBytes/c.Workers || c.WAL.Directory == "" || c.WAL.MaxMB < 1 || c.WAL.MaxMB > 1<<32 || c.WAL.RetryMS < 1 || c.WAL.MaxRetryMS < c.WAL.RetryMS || c.WAL.MaxRetryMS > 86400000 {
		return errors.New("invalid writer buffer, workers or WAL limits")
	}
	return nil
}

var kinds = []string{"meta", "seen", "health", "hint", "import"}
var statsKey = []byte("counters")

type Queue struct {
	barrier                   sync.RWMutex
	cfg                       Config
	db                        *bolt.DB
	sink                      Sink
	signals                   map[string]chan struct{}
	slots                     chan struct{}
	wg                        sync.WaitGroup
	stop                      chan struct{}
	cancel                    context.CancelFunc
	onCommit                  func(model.Torrent)
	maxKeys, activityKeys     int
	written, batches, retries atomic.Uint64
	lastWrite                 atomic.Int64
}

func Open(c Config, s Sink, maxKeys, activityKeys int, onCommit func(model.Torrent), recoverMeta ...func(model.Torrent)) (*Queue, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.WAL.Directory, 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(c.WAL.Directory, "outbox.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	db.MaxBatchDelay = time.Millisecond
	q := &Queue{cfg: c, db: db, sink: s, maxKeys: maxKeys, activityKeys: activityKeys, onCommit: onCommit, signals: make(map[string]chan struct{}), stop: make(chan struct{}), slots: make(chan struct{}, c.Workers)}
	err = db.Update(func(tx *bolt.Tx) error {
		if _, e := tx.CreateBucketIfNotExists(statsKey); e != nil {
			return e
		}
		for _, kind := range kinds {
			q.signals[kind] = make(chan struct{}, 1)
			for _, name := range []string{kind, kind + "-keys"} {
				if _, e := tx.CreateBucketIfNotExists([]byte(name)); e != nil {
					return e
				}
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	if len(recoverMeta) > 0 {
		err = db.View(func(tx *bolt.Tx) error {
			return tx.Bucket([]byte("meta")).ForEach(func(_, v []byte) error {
				if len(v) < 16 {
					return errors.New("bad pending metadata")
				}
				var t model.Torrent
				if e := decodeRow(v[16:], &t); e != nil {
					return e
				}
				for _, f := range recoverMeta {
					f(t)
				}
				return nil
			})
		})
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel = cancel
	for _, k := range kinds {
		q.wg.Add(1)
		go q.run(ctx, k)
	}
	return q, nil
}

func u64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
func num(v []byte) int64 {
	if len(v) < 8 {
		return 0
	}
	return int64(binary.BigEndian.Uint64(v))
}
func counter(tx *bolt.Tx, k string) int64 { return num(tx.Bucket(statsKey).Get([]byte(k))) }
func set(tx *bolt.Tx, k string, n int64) error {
	return tx.Bucket(statsKey).Put([]byte(k), u64(uint64(n)))
}
func key(k string, t model.Torrent) []byte {
	v := t.Scope + "\x00" + t.ID
	if k != "meta" {
		v += "\x00" + t.Source
	}
	return []byte(v)
}
func coalesce(kind string, old, next model.Torrent) model.Torrent {
	switch kind {
	case "meta":
		if len(old.Files) >= len(next.Files) {
			return old
		}
	case "seen":
		if old.FirstSeen.Before(next.FirstSeen) {
			next.FirstSeen = old.FirstSeen
		}
		if old.LastSeen.After(next.LastSeen) {
			next.LastSeen = old.LastSeen
		}
	default:
		if !old.LastSeen.Before(next.LastSeen) {
			return old
		}
	}
	return next
}

// Payload = oldest enqueue time, unique revision, JSON record. An in-flight
// replacement keeps the original deadline but gets a new revision.
func (q *Queue) put(tx *bolt.Tx, kind string, t model.Torrent) error {
	b := tx.Bucket([]byte(kind))
	keys := tx.Bucket([]byte(kind + "-keys"))
	k := key(kind, t)
	pos := keys.Get(k)
	at := time.Now().UnixMilli()
	rev, err := b.NextSequence()
	if err != nil {
		return err
	}
	prev := b.Get(pos)
	if pos == nil {
		limit := q.maxKeys
		if kind == "seen" {
			limit = q.activityKeys
		}
		n := counter(tx, kind)
		if n >= int64(limit) {
			return model.ErrBusy
		}
		if err = set(tx, kind, n+1); err != nil {
			return err
		}
		pos = u64(rev)
		if err = keys.Put(k, pos); err != nil {
			return err
		}
	} else {
		if len(prev) < 16 {
			return errors.New("inconsistent outbox index")
		}
		at = num(prev)
		var older model.Torrent
		if err = decodeRow(prev[16:], &older); err != nil {
			return err
		}
		t = coalesce(kind, older, t)
	}
	var payload any = pendingRow{Torrent: t, Enriched: t.EnrichedAt}
	if q.cfg.Basic {
		if kind != "meta" || t.Private {
			return errors.New("invalid basic stream")
		}
		payload = t.Basic()
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(data)+16 > q.cfg.MaxBatchBytes {
		return fmt.Errorf("row exceeds writer.max_batch_bytes (%d)", q.cfg.MaxBatchBytes)
	}
	delta := int64(len(data) + 16 - len(prev))
	total := counter(tx, "total") + delta
	if total > q.cfg.WAL.MaxMB<<20 {
		return model.ErrBusy
	}
	if err = set(tx, "total", total); err != nil {
		return err
	}
	if err = set(tx, kind+"-bytes", counter(tx, kind+"-bytes")+delta); err != nil {
		return err
	}
	return b.Put(pos, append(append(u64(uint64(at)), u64(rev)...), data...))
}
func (q *Queue) notify(k string) {
	select {
	case q.signals[k] <- struct{}{}:
	default:
	}
}

// AddHints commits a complete import group or none of it. Serial HTTP
// readers should not pay one durable sync per line.
func (q *Queue) AddHints(ctx context.Context, rows []model.Torrent) error {
	q.barrier.RLock()
	defer q.barrier.RUnlock()
	if len(rows) == 0 {
		return nil
	}
	if len(rows) > q.maxKeys && len(rows) > 1 {
		return errors.New("import group exceeds queue capacity")
	}
	err := q.db.Update(func(tx *bolt.Tx) error {
		for _, row := range rows {
			if e := ctx.Err(); e != nil {
				return e
			}
			if row.Unverified {
				if err := q.put(tx, "import", row); err != nil {
					return err
				}
				if err := q.put(tx, "seen", model.Torrent{Scope: row.Scope, ID: row.ID, Source: row.Source, FirstSeen: row.FirstSeen, LastSeen: row.LastSeen}); err != nil {
					return err
				}
				row.ID = row.V1
				if row.ID == "" {
					row.ID = row.V2
				}
			}
			if e := q.put(tx, "hint", row); e != nil {
				return e
			}
		}
		return nil
	})
	if err == nil {
		q.notify("hint")
		for _, row := range rows {
			if row.Unverified {
				q.notify("import")
				q.notify("seen")
				break
			}
		}
	}
	return err
}
func (q *Queue) Add(ctx context.Context, kind string, t model.Torrent) error {
	q.barrier.RLock()
	defer q.barrier.RUnlock()
	if _, ok := q.signals[kind]; !ok {
		return errors.New("invalid write stream")
	}
	if kind == "health" && (t.Seeders == nil || t.Leechers == nil) {
		return errors.New("missing health measurement")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := q.db.Batch(func(tx *bolt.Tx) error {
		if err := q.put(tx, kind, t); err != nil {
			return err
		}
		if kind == "meta" && !q.cfg.Basic {
			seen := model.Torrent{Scope: t.Scope, ID: t.ID, Source: t.Source, FirstSeen: t.FirstSeen, LastSeen: t.LastSeen}
			return q.put(tx, "seen", seen)
		}
		return nil
	})
	if err == nil {
		q.notify(kind)
		if kind == "meta" && !q.cfg.Basic {
			q.notify("seen")
		}
	}
	return err
}

type entry struct {
	pos, rev []byte
	t        model.Torrent
}

func (q *Queue) threshold(k string) (Threshold, int) {
	if k == "seen" {
		return q.cfg.Activity, q.activityKeys
	}
	return q.cfg.Threshold, q.maxKeys
}

func (q *Queue) waitTime(k string) (time.Duration, error) {
	d := time.Duration(-1)
	conf, limit := q.threshold(k)
	err := q.db.View(func(tx *bolt.Tx) error {
		n := counter(tx, k)
		if n == 0 {
			return nil
		}
		if n >= int64(min(limit, conf.BatchSize)) || counter(tx, k+"-bytes") >= int64(q.cfg.MaxBatchBytes) || counter(tx, "total") >= q.cfg.WAL.MaxMB<<19 {
			d = 0
			return nil
		}
		_, v := tx.Bucket([]byte(k)).Cursor().First()
		d = max(0, time.Until(time.UnixMilli(num(v)+int64(conf.FlushMS))))
		return nil
	})
	return d, err
}
func (q *Queue) send(ctx context.Context, k string) (bool, error) {
	select {
	case q.slots <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-q.slots }()
	q.barrier.RLock()
	defer q.barrier.RUnlock()
	cfg, _ := q.threshold(k)
	var snapshot []entry
	err := q.db.View(func(tx *bolt.Tx) error {
		cur := tx.Bucket([]byte(k)).Cursor()
		used := 0
		for p, v := cur.First(); p != nil && len(snapshot) < cfg.BatchSize; p, v = cur.Next() {
			if len(v) < 16 {
				return errors.New("bad outbox record")
			}
			if used+len(v) > q.cfg.MaxBatchBytes && used != 0 {
				break
			}
			used += len(v)
			e := entry{pos: bytes.Clone(p), rev: bytes.Clone(v[8:16])}
			if err := decodeRow(v[16:], &e.t); err != nil {
				return err
			}
			snapshot = append(snapshot, e)
		}
		return nil
	})
	if err != nil || len(snapshot) == 0 {
		return false, err
	}
	rows := make([]model.Torrent, len(snapshot))
	for i, e := range snapshot {
		rows[i] = e.t
	}
	op, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = q.sink.Insert(op, k, rows); err != nil {
		return false, err
	}
	err = q.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(k))
		keys := tx.Bucket([]byte(k + "-keys"))
		var n, size int64
		for _, e := range snapshot {
			v := b.Get(e.pos)
			if len(v) < 16 || !bytes.Equal(v[8:16], e.rev) {
				continue
			}
			size += int64(len(v))
			n++
			if err := keys.Delete(key(k, e.t)); err != nil {
				return err
			}
			if err := b.Delete(e.pos); err != nil {
				return err
			}
		}
		if err := set(tx, k, counter(tx, k)-n); err != nil {
			return err
		}
		if err := set(tx, k+"-bytes", counter(tx, k+"-bytes")-size); err != nil {
			return err
		}
		return set(tx, "total", counter(tx, "total")-size)
	})
	if err != nil {
		return false, err
	}
	if k == "meta" && q.onCommit != nil {
		for _, e := range snapshot {
			q.onCommit(e.t)
		}
	}
	q.batches.Add(1)
	if k == "meta" || k == "import" {
		q.written.Add(uint64(len(rows)))
	}
	q.lastWrite.Store(time.Now().UnixMilli())
	return true, nil
}
func (q *Queue) run(ctx context.Context, k string) {
	defer q.wg.Done()
	backoff := q.cfg.WAL.RetryMS
	draining := false
	for ctx.Err() == nil {
		if !draining {
			d, err := q.waitTime(k)
			if err != nil {
				slog.Error("outbox read", "error", err)
				return
			}
			if d != 0 {
				var timer <-chan time.Time
				if d > 0 {
					timer = time.After(d)
				}
				select {
				case <-q.stop:
					draining = true
				case <-q.signals[k]:
					continue
				case <-timer:
				}
			}
		}
		ok, err := q.send(ctx, k)
		if err != nil {
			if draining || ctx.Err() != nil {
				return
			}
			q.retries.Add(1)
			slog.Warn("write retained for retry", "stream", k, "error", err, "retry_ms", backoff)
			select {
			case <-q.stop:
				return
			case <-time.After(time.Duration(backoff) * time.Millisecond):
			}
			backoff = min(q.cfg.WAL.MaxRetryMS, backoff*2)
		} else if draining && !ok {
			return
		} else {
			backoff = q.cfg.WAL.RetryMS
		}
	}
}
func (q *Queue) Stats(s *model.Stats) {
	_ = q.db.View(func(tx *bolt.Tx) error {
		s.WALBytes = counter(tx, "total")
		for _, k := range kinds {
			s.Buffered += int(counter(tx, k))
		}
		return nil
	})
	s.Written = q.written.Load()
	s.Batches = q.batches.Load()
	s.Retries = q.retries.Load()
	if n := q.lastWrite.Load(); n > 0 {
		s.LastWrite = time.UnixMilli(n)
	}
}
func (q *Queue) Close(ctx context.Context) error {
	close(q.stop)
	done := make(chan struct{})
	go func() { q.wg.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		q.cancel()
		<-done
	case <-done:
	}
	q.cancel()
	return errors.Join(ctx.Err(), q.db.Close())
}
