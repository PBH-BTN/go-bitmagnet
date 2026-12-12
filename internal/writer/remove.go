package writer

import (
	"bytes"
	"context"
	"errors"

	bolt "go.etcd.io/bbolt"
	"magnetharvester/internal/model"
)

// Remove waits for in-flight inserts, erases only the selected keys from the
// durable outbox and keeps senders paused until ClickHouse acknowledges removal.
// Network I/O never runs inside the bbolt write transaction.
func (q *Queue) Remove(ctx context.Context, rows []model.Torrent, commit func() error) error {
	if q.cfg.Basic || len(rows) == 0 || commit == nil {
		return model.ErrInvalid
	}
	q.barrier.Lock()
	defer q.barrier.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := q.db.Update(func(tx *bolt.Tx) error {
		for _, kind := range kinds {
			keys := tx.Bucket([]byte(kind + "-keys"))
			b := tx.Bucket([]byte(kind))
			var removed, size int64
			for _, row := range rows {
				if err := ctx.Err(); err != nil {
					return err
				}
				ids := []string{row.ID}
				if kind == "hint" {
					ids = []string{row.V1, row.V2}
				}
				for _, id := range ids {
					if id == "" {
						continue
					}
					prefix := key(kind, model.Torrent{Scope: row.Scope, ID: id})
					cur := keys.Cursor()
					for k, pos := cur.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, pos = cur.Seek(prefix) {
						if kind == "meta" && !bytes.Equal(k, prefix) {
							break
						}
						v := b.Get(pos)
						if len(v) < 16 {
							return errors.New("inconsistent outbox during removal")
						}
						size += int64(len(v))
						removed++
						if err := b.Delete(pos); err != nil {
							return err
						}
						if err := cur.Delete(); err != nil {
							return err
						}
					}
				}
			}
			if removed > 0 {
				for k, n := range map[string]int64{kind: removed, kind + "-bytes": size, "total": size} {
					if counter(tx, k) < n {
						return errors.New("inconsistent outbox counters")
					}
					if err := set(tx, k, counter(tx, k)-n); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return commit()
}
