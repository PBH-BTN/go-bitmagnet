package ingest

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"magnetharvester/internal/model"
)

type blockReader interface {
	Blocked(context.Context) ([]model.Torrent, error)
}

func blockKeys(t model.Torrent) []string {
	return append(aliases(t), t.Scope+":"+t.ID)
}

func (s *Service) denied(key string) bool {
	b := s.blocked.Load()
	if b == nil {
		// Do not admit new unverified network work until the startup blocklist is known.
		_, requiresList := s.Catalog.(blockReader)
		return requiresList
	}
	return (*b)[key]
}

func (s *Service) ReloadBlocks(ctx context.Context) error {
	src, ok := s.Catalog.(blockReader)
	if !ok {
		return nil
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	rows, err := src.Blocked(ctx)
	if err != nil {
		return err
	}
	keys := make(map[string]bool, len(rows)*2)
	for _, t := range rows {
		for _, k := range blockKeys(t) {
			keys[k] = true
		}
	}
	s.blocked.Store(&keys)
	return nil
}

func (s *Service) apply(t *model.Torrent, ch model.Change) error {
	switch ch.Action {
	case "hide":
		if t.Blocked {
			return model.ErrInvalid
		}
		t.Hidden = true
	case "block":
		t.Hidden, t.Blocked = true, true
	case "restore":
		t.Hidden, t.Blocked = false, false
	case "classify":
		if ch.Category != "" {
			t.Category = ch.Category
		}
		if ch.ContentType != "" && ch.ContentType != t.ContentType {
			t.ContentType = ch.ContentType
			t.TMDBID, t.IMDBID, t.Overview, t.PosterPath, t.Genres, t.EnrichedAt = 0, "", "", "", nil, 0
		}
	case "add_tags", "remove_tags", "set_tags":
		tags := map[string]bool{}
		if ch.Action != "set_tags" {
			for _, tag := range t.Tags {
				tags[tag] = true
			}
		}
		for _, tag := range ch.Tags {
			if ch.Action == "remove_tags" {
				delete(tags, tag)
			} else {
				tags[tag] = true
			}
		}
		if len(tags) > 64 {
			return model.ErrInvalid
		}
		t.Tags = slices.Sorted(maps.Keys(tags))
	default:
		return model.ErrInvalid
	}
	return nil
}

// Mutations are serialized by the designated administration process. Each
// change reads one set and sends one native block, never one query per ID.
func (s *Service) Manage(ctx context.Context, ch model.Change) (int, error) {
	if s.cfg.Mode == "basic" {
		return 0, model.ErrInvalid
	}
	if err := ch.Validate(); err != nil {
		return 0, err
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	r, err := s.Search(ctx, model.Search{Scope: ch.Scope, Hashes: ch.IDs, Visibility: "all", Limit: len(ch.IDs), IncludeFiles: ch.Action == "reclassify"})
	if err != nil {
		return 0, err
	}
	if len(r.Items) != len(ch.IDs) {
		return 0, model.ErrNotFound
	}
	if ch.Action == "delete" {
		if err := s.deleteRows(ctx, r.Items); err != nil {
			return 0, err
		}
		return len(r.Items), nil
	}
	if ch.Action == "reclassify" {
		if s.engine.ValidateReprocess(ch.Reprocess) != nil {
			return 0, model.ErrInvalid
		}
		if err := s.reprocessRows(ctx, r.Items, ch.Reprocess); err != nil {
			return 0, err
		}
		return len(r.Items), nil
	}
	for i := range r.Items {
		if err = s.apply(&r.Items[i], ch); err != nil {
			return 0, err
		}
	}
	if err = s.save(ctx, r.Items); err != nil {
		return 0, err
	}
	if ch.Action == "block" || ch.Action == "restore" {
		next := map[string]bool{}
		if old := s.blocked.Load(); old != nil {
			next = maps.Clone(*old)
		}
		for _, t := range r.Items {
			for _, k := range blockKeys(t) {
				if t.Blocked {
					next[k] = true
				} else {
					delete(next, k)
				}
			}
		}
		s.blocked.Store(&next)
	}
	return len(r.Items), nil
}

func (s *Service) save(ctx context.Context, rows []model.Torrent) error {
	if len(rows) == 0 {
		return nil
	}
	now := uint64(time.Now().UnixNano())
	for i := range rows {
		rows[i].Revision = max(now, rows[i].Revision+1)
	}
	if err := s.Catalog.Insert(ctx, "edit", rows); err != nil {
		return err
	}
	for _, t := range rows {
		if t.Hidden || t.Blocked {
			s.local.reset()
			break
		}
		s.local.remember(t)
	}
	return nil
}

// Keyset pagination keeps a stable cursor as the unclassified set shrinks.
func (s *Service) Reprocess(ctx context.Context, scope string, missingOnly bool) (int, error) {
	if s.cfg.Mode == "basic" {
		return 0, model.ErrInvalid
	}
	n := 0
	opts := model.BatchOptions{Scope: scope, Orphans: missingOnly}
	var cursor string
	created := time.Now().UTC()
	for ctx.Err() == nil {
		next, count, done, err := s.process(ctx, opts, created, cursor, 100)
		if err != nil {
			return n, err
		}
		n += count
		if done {
			return n, nil
		}
		if next <= cursor {
			return n, model.ErrInvalid
		}
		cursor = next
	}
	return n, ctx.Err()
}

type Enricher interface {
	Enrich(context.Context, model.Media) (model.Media, error)
}

// External I/O never holds the edit lock. A change made while the HTTP call
// was in flight wins, including a block, a manual classification, or a tag.
func (s *Service) enrichBatch(ctx context.Context, engine Enricher, after string) (string, error) {
	q := model.Search{Scope: "public", Sort: "id", AfterID: after, PublicOnly: true, ContentType: "movie,tv_show", EnrichBefore: uint64(time.Now().Add(-30 * 24 * time.Hour).Unix()), Limit: 32}
	r, err := s.Search(ctx, q)
	if err != nil {
		return "", err
	}
	if len(r.Items) == 0 {
		return "", nil
	}
	ready := map[string]model.Torrent{}
	var ids []string
	for _, t := range r.Items {
		if t.Private || t.Scope != "public" || t.Blocked || t.Hidden {
			continue
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		m, e := engine.Enrich(ctx, t.Media)
		if e != nil {
			// Avoid logging request URLs containing credentials or query terms.
			err = errors.New("TMDB request failed")
			break
		}
		t.Media = m
		t.EnrichedAt = uint64(time.Now().Unix())
		ids = append(ids, t.ID)
		ready[t.ID] = t
	}
	if len(ids) > 0 {
		s.edits.Lock()
		defer s.edits.Unlock()
		live, e := s.Search(ctx, model.Search{Scope: "public", PublicOnly: true, Hashes: ids, Limit: len(ids)})
		if e != nil {
			return "", e
		}
		var changed []model.Torrent
		for _, t := range live.Items {
			if update, ok := ready[t.ID]; ok && t.Revision == update.Revision {
				changed = append(changed, update)
			}
		}
		if e = s.save(ctx, changed); e != nil {
			return "", e
		}
	}
	if !r.HasMore {
		return "", err
	}
	return r.Items[len(r.Items)-1].ID, err
}

func (s *Service) RunEnrichment(ctx context.Context, engine Enricher) {
	var cursor string
	for ctx.Err() == nil {
		var err error
		cursor, err = s.enrichBatch(ctx, engine, cursor)
		if err == nil && cursor != "" {
			continue
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("media enrichment incomplete, retrying later")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
	}
}
