package ingest

import (
	"context"
	"magnetharvester/internal/model"
	"time"
)

var _ model.Jobs = (*Service)(nil)

func (s *Service) Jobs(ctx context.Context, q model.JobQuery) (model.JobPage, error) {
	if s.jobs == nil {
		return model.JobPage{}, model.ErrInvalid
	}
	return s.jobs.Jobs(ctx, q)
}
func (s *Service) Enqueue(ctx context.Context, opts model.BatchOptions) (model.Job, error) {
	if s.jobs == nil || s.cfg.DisableJobs || opts.Normalize() != nil || s.engine.ValidateReprocess(opts.ReprocessOptions) != nil {
		return model.Job{}, model.ErrInvalid
	}
	return s.jobs.Enqueue(ctx, opts)
}
func (s *Service) PurgeJobs(ctx context.Context, f model.JobFilter) (int, error) {
	if s.jobs == nil {
		return 0, model.ErrInvalid
	}
	return s.jobs.PurgeJobs(ctx, f)
}
func (s *Service) QueueMetrics(ctx context.Context, q model.MetricQuery) ([]model.QueueBucket, error) {
	if s.jobs == nil {
		return nil, model.ErrInvalid
	}
	return s.jobs.QueueMetrics(ctx, q)
}
func (s *Service) TorrentMetrics(ctx context.Context, q model.MetricQuery) ([]model.TorrentBucket, error) {
	src, ok := s.Catalog.(interface {
		TorrentMetrics(context.Context, model.MetricQuery) ([]model.TorrentBucket, error)
	})
	if !ok || s.jobs == nil {
		return nil, model.ErrInvalid
	}
	return src.TorrentMetrics(ctx, q)
}
func (s *Service) RunJobs(ctx context.Context) error {
	if s.jobs == nil || s.cfg.DisableJobs {
		return model.ErrInvalid
	}
	return s.jobs.Run(ctx, s.process)
}

// Keep a stable keyset cursor when a workflow changes or removes a match.
// At most one local classifier batch holds the same lock as manual edits.
func (s *Service) process(ctx context.Context, opts model.BatchOptions, created time.Time, cursor string, limit int) (string, int, bool, error) {
	if s.engine.ValidateReprocess(opts.ReprocessOptions) != nil {
		return cursor, 0, false, model.ErrInvalid
	}
	q := model.Search{Scope: opts.Scope, Sort: "id", Visibility: "all", IncludeFiles: true, AfterID: cursor, Limit: limit, Unclassified: opts.Orphans, ContentTypes: opts.ContentTypes, CreatedBefore: created}
	s.edits.Lock()
	defer s.edits.Unlock()
	r, err := s.Search(ctx, q)
	if err != nil {
		return cursor, 0, false, err
	}
	n := len(r.Items)
	if n == 0 {
		return cursor, 0, true, nil
	}
	last := r.Items[n-1].ID
	if err := s.reprocessRows(ctx, r.Items, opts.ReprocessOptions); err != nil {
		return cursor, 0, false, err
	}
	return last, n, !r.HasMore, nil
}

func (s *Service) reprocessRows(ctx context.Context, rows []model.Torrent, opts model.ReprocessOptions) error {
	var keep, discard []model.Torrent
	for _, t := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		remove, err := s.evaluate(ctx, &t, opts)
		if err != nil {
			return err
		}
		if remove {
			discard = append(discard, t)
		} else {
			keep = append(keep, t)
		}
	}
	if err := s.save(ctx, keep); err != nil {
		return err
	}
	if len(discard) > 0 {
		return s.deleteRows(ctx, discard)
	}
	return nil
}
