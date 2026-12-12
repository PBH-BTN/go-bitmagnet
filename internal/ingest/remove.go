package ingest

import (
	"context"
	"maps"

	"magnetharvester/internal/model"
)

// The caller holds edits. Explicit deletion removes the block too, so future
// discoveries may collect the hash again. Blocking is the persistent opt-out.
func (s *Service) deleteRows(ctx context.Context, rows []model.Torrent) error {
	dst, ok := s.Catalog.(interface {
		Delete(context.Context, []model.Torrent) error
	})
	if !ok || s.cfg.Mode != "full" {
		return model.ErrInvalid
	}
	return s.q.Remove(ctx, rows, func() error {
		err := dst.Delete(ctx, rows)
		s.local.reset()
		s.idx.mu.Lock()
		defer s.idx.mu.Unlock()
		var blocks map[string]bool
		if old := s.blocked.Load(); old != nil {
			blocks = maps.Clone(*old)
		}
		for _, row := range rows {
			for _, k := range blockKeys(row) {
				for _, l := range []*lru{s.idx.known, s.idx.failed} {
					if e := l.keys[k]; e != nil {
						delete(l.keys, k)
						l.order.Remove(e)
					}
				}
				delete(s.idx.staged, k)
				if err == nil {
					delete(blocks, k)
				}
			}
		}
		if blocks != nil {
			s.blocked.Store(&blocks)
		}
		return err
	})
}
