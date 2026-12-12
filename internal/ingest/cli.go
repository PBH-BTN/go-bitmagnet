package ingest

import (
	"context"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

// ProcessHashes resolves every v1/v2 identifier before applying the workflow.
// Multiple aliases of a hybrid torrent must not reprocess it twice.
func (s *Service) ProcessHashes(ctx context.Context, scope string, hashes []string, opts model.ReprocessOptions) (int, error) {
	if s.cfg.Mode != "full" || len(hashes) == 0 || len(hashes) > 100 || scope != "public" && scope != "i2p" {
		return 0, model.ErrInvalid
	}
	if err := s.engine.ValidateReprocess(opts); err != nil {
		return 0, err
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	result, err := s.Search(ctx, model.Search{Scope: scope, Hashes: hashes, IncludeFiles: true, Limit: 100})
	if err != nil {
		return 0, err
	}
	if result.HasMore {
		return 0, model.ErrInvalid
	}
	targets := make([]model.Torrent, 0, len(result.Items))
	seen := map[string]bool{}
	for _, raw := range hashes {
		hash := strings.ToLower(raw)
		if len(hash) != 40 && len(hash) != 64 {
			return 0, model.ErrInvalid
		}
		var target *model.Torrent
		for i := range result.Items {
			t := &result.Items[i]
			if t.Hidden || t.Blocked || t.Scope != scope || hash != t.V1 && hash != t.V2 && hash != t.ID {
				continue
			}
			if target != nil && target.ID != t.ID {
				return 0, model.ErrInvalid
			}
			target = t
		}
		if target == nil {
			return 0, model.ErrNotFound
		}
		if !seen[target.ID] {
			targets = append(targets, *target)
			seen[target.ID] = true
		}
	}
	if err := s.reprocessRows(ctx, targets, opts); err != nil {
		return 0, err
	}
	return len(targets), nil
}

// ReprocessWith is the foreground equivalent of one queued reprocessing job.
// The fixed cutoff and keyset cursor prevent a concurrent import extending it.
func (s *Service) ReprocessWith(ctx context.Context, opts model.BatchOptions) (int, error) {
	if s.cfg.Mode != "full" || opts.Purge || opts.Normalize() != nil {
		return 0, model.ErrInvalid
	}
	if err := s.engine.ValidateReprocess(opts.ReprocessOptions); err != nil {
		return 0, err
	}
	count, cursor, created := 0, "", time.Now().UTC()
	for ctx.Err() == nil {
		next, n, done, err := s.process(ctx, opts, created, cursor, min(opts.BatchSize, opts.ChunkSize))
		if err != nil {
			return count, err
		}
		count += n
		if done {
			return count, nil
		}
		if n == 0 || next <= cursor {
			return count, model.ErrInvalid
		}
		cursor = next
	}
	return count, ctx.Err()
}
