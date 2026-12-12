package ingest

import (
	"container/list"
	"context"
	"strconv"
	"strings"
	"sync"

	"magnetharvester/internal/classifier"
	"magnetharvester/internal/config"
	"magnetharvester/internal/model"
)

// ClassifierOptions intentionally leaves external clients unset. TMDB runs
// only on the dedicated enrichment worker with an explicit application route.
func ClassifierOptions(cfg config.Config) classifier.Options {
	c := cfg.Classifier
	return classifier.Options{RulesFile: c.RulesFile, Language: c.Language, Workflow: c.Workflow, WorkflowFiles: c.WorkflowFiles,
		Flags: c.Flags, Keywords: c.Keywords, Extensions: c.Extensions, DeleteXXX: c.DeleteXXX}
}

func (s *Service) evaluate(ctx context.Context, t *model.Torrent, opts model.ReprocessOptions) (bool, error) {
	if t.BaseCategory != "" {
		t.Category = t.BaseCategory
	}
	result, err := s.engine.EvaluateWith(ctx, *t, opts)
	if err != nil {
		return false, err
	}
	if result.Delete {
		return true, nil
	}
	t.Media = result.Media
	t.Tags = result.Tags
	t.EnrichedAt = 0
	if !result.Enrich || opts.APIsDisabled {
		t.EnrichedAt = 1 << 62
	}
	return false, nil
}

type localContent struct {
	mu   sync.Mutex
	max  int
	lru  list.List
	keys map[string]*list.Element
}
type localEntry struct {
	keys  []string
	media model.Media
}

func newLocalContent(max int) *localContent {
	return &localContent{max: max, keys: map[string]*list.Element{}}
}
func contentKeys(scope string, m model.Media, byID bool) []string {
	prefix := scope + "\x00" + m.ContentType + "\x00"
	var keys []string
	if byID {
		if m.TMDBID > 0 {
			keys = append(keys, prefix+"tmdb:"+strconv.Itoa(m.TMDBID))
		}
		if m.IMDBID != "" {
			keys = append(keys, prefix+"imdb:"+strings.ToLower(m.IMDBID))
		}
	} else if title := strings.ToLower(strings.Join(strings.Fields(m.Title), " ")); title != "" {
		keys = append(keys, prefix+"title:"+title+"\x00"+strconv.Itoa(m.Year))
	}
	return keys
}
func (c *localContent) evict(e *list.Element) {
	for _, k := range e.Value.(localEntry).keys {
		delete(c.keys, k)
	}
	c.lru.Remove(e)
}
func (c *localContent) remember(t model.Torrent) {
	if c == nil || c.max <= 0 || t.Private || t.Hidden || t.Blocked || t.TMDBID == 0 && t.IMDBID == "" {
		return
	}
	keys := append(contentKeys(t.Scope, t.Media, true), contentKeys(t.Scope, t.Media, false)...)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if e := c.keys[k]; e != nil {
			c.evict(e)
		}
	}
	m := t.Media
	m.Genres = append([]string(nil), m.Genres...)
	m.Languages = append([]string(nil), m.Languages...)
	e := c.lru.PushFront(localEntry{keys, m})
	for _, k := range keys {
		c.keys[k] = e
	}
	if c.lru.Len() > c.max {
		c.evict(c.lru.Back())
	}
}
func (c *localContent) reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.keys)
	c.lru.Init()
}
func (c *localContent) lookup(ctx context.Context, scope string, m model.Media, byID bool) (model.Media, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range contentKeys(scope, m, byID) {
		if e := c.keys[k]; e != nil {
			c.lru.MoveToFront(e)
			v := e.Value.(localEntry).media
			v.Genres = append([]string(nil), v.Genres...)
			v.Languages = append([]string(nil), v.Languages...)
			return v, true, nil
		}
	}
	return model.Media{}, false, ctx.Err()
}
