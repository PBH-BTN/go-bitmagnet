package classifier

import (
	"cmp"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"magnetharvester/internal/model"
)

type tmdb struct {
	client                   http.Client
	apiKey, bearer, language string
	interval, ttl            time.Duration
	capacity                 int
	mu                       sync.Mutex
	next, cooldown           time.Time
	entries                  map[query]*list.Element
	lru                      list.List
	pending                  map[query]*lookup
}

type query struct {
	kind, title, imdb string
	year, id          int
}

type lookup struct {
	query   query
	result  model.Media
	err     error
	ready   chan struct{}
	expires time.Time
}

var (
	errUnknownID = errors.New("unknown TMDB ID")
	v3Key        = regexp.MustCompile(`^[[:xdigit:]]{32}$`)
	bearerToken  = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)
	localeRE     = regexp.MustCompile(`^[a-z]{2}(-[a-zA-Z]{2})?$`)
	posterRE     = regexp.MustCompile(`^/[a-zA-Z0-9_-]+\.(?:jpg|png|webp)$`)
)

func newTMDB(opts Options) (*tmdb, error) {
	key := strings.TrimSpace(opts.TMDBKey)
	if key == "" {
		return nil, nil
	}
	if opts.Client == nil || opts.Client.Transport == nil {
		return nil, errors.New("TMDB requires an explicit HTTP client and transport")
	}
	if opts.CacheSize < 0 || opts.CacheTTL < 0 || opts.MinInterval < 0 {
		return nil, errors.New("negative TMDB cache or rate limit")
	}
	db := &tmdb{
		client: http.Client{Transport: opts.Client.Transport, Timeout: opts.Client.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		language: cmp.Or(opts.Language, "zh-CN"),
		capacity: cmp.Or(opts.CacheSize, 2048),
		ttl:      cmp.Or(opts.CacheTTL, 6*time.Hour),
		interval: cmp.Or(opts.MinInterval, 250*time.Millisecond),
		entries:  make(map[query]*list.Element), pending: make(map[query]*lookup),
	}
	if !localeRE.MatchString(db.language) {
		return nil, errors.New("invalid TMDB language")
	}
	if v3Key.MatchString(key) {
		db.apiKey = key
	} else {
		if len(key) > 7 && strings.EqualFold(key[:7], "Bearer ") {
			key = strings.TrimSpace(key[7:])
		}
		if len(key) > 4096 || !bearerToken.MatchString(key) {
			return nil, errors.New("invalid TMDB access token")
		}
		db.bearer = key
	}
	return db, nil
}

// Enrich operates on public metadata only. Callers must check scope and
// privacy before supplying the record. Never attach a release to an ambiguous
// search hit, or share track, season or codec fields through the title cache.
func (e *Engine) Enrich(ctx context.Context, m model.Media) (model.Media, error) {
	if e.tmdb == nil || m.ContentType != "movie" && m.ContentType != "tv_show" {
		return m, nil
	}
	q := query{kind: "movie"}
	if m.ContentType == "tv_show" {
		q.kind = "tv"
	}
	switch {
	case m.TMDBID > 0 && m.TMDBID <= 2147483647:
		q.id = m.TMDBID
	case imdbID.MatchString(m.IMDBID):
		q.imdb = m.IMDBID
	case m.TMDBID != 0 || m.IMDBID != "" || len(m.Title) > 512 || strings.TrimSpace(m.Title) == "":
		return m, nil
	default:
		q.title = strings.ToLower(strings.Join(strings.Fields(m.Title), " "))
		q.year = m.Year
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	hit, err := e.tmdb.lookup(ctx, q)
	if err != nil || hit.TMDBID == 0 {
		return m, err
	}
	if m.IMDBID != "" && hit.IMDBID != "" && m.IMDBID != hit.IMDBID {
		return m, nil
	}
	return mergeContent(m, hit), nil
}

func mergeContent(m, hit model.Media) model.Media {
	m.TMDBID = cmp.Or(hit.TMDBID, m.TMDBID)
	m.IMDBID = cmp.Or(hit.IMDBID, m.IMDBID)
	m.Year = cmp.Or(m.Year, hit.Year)
	m.Title = cmp.Or(hit.Title, m.Title)
	m.Overview = cmp.Or(hit.Overview, m.Overview)
	m.PosterPath = cmp.Or(hit.PosterPath, m.PosterPath)
	if len(m.Languages) == 0 {
		m.Languages = slices.Clone(hit.Languages)
	}
	m.Genres = slices.Clone(m.Genres)
	for _, g := range hit.Genres {
		if !slices.Contains(m.Genres, g) {
			m.Genres = append(m.Genres, g)
		}
	}
	return m
}

func (d *tmdb) lookup(ctx context.Context, q query) (model.Media, error) {
	d.mu.Lock()
	if element := d.entries[q]; element != nil {
		item := element.Value.(*lookup)
		if time.Now().Before(item.expires) {
			d.lru.MoveToFront(element)
			d.mu.Unlock()
			return item.result, nil
		}
		d.lru.Remove(element)
		delete(d.entries, q)
	}
	if current := d.pending[q]; current != nil {
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return model.Media{}, ctx.Err()
		case <-current.ready:
			return current.result, current.err
		}
	}
	item := &lookup{query: q, ready: make(chan struct{})}
	d.pending[q] = item
	d.mu.Unlock()
	item.result, item.err = d.resolve(ctx, q)
	if errors.Is(item.err, errUnknownID) {
		// A stale ID is a permanent miss for this query, not a service outage.
		item.err = nil
	}
	d.mu.Lock()
	delete(d.pending, q)
	if item.err == nil {
		ttl := d.ttl
		if item.result.TMDBID == 0 {
			ttl = min(ttl, 10*time.Minute)
		}
		item.expires = time.Now().Add(ttl)
		d.entries[q] = d.lru.PushFront(item)
		if d.lru.Len() > d.capacity {
			old := d.lru.Remove(d.lru.Back()).(*lookup)
			delete(d.entries, old.query)
		}
	}
	close(item.ready)
	d.mu.Unlock()
	return item.result, item.err
}

// Each request, including the details lookup, uses the same per-engine limit.
func (d *tmdb) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		d.mu.Lock()
		now := time.Now()
		if now.Before(d.cooldown) {
			d.mu.Unlock()
			return errors.New("TMDB rate limited")
		}
		delay := d.next.Sub(now)
		if delay <= 0 {
			d.next = now.Add(d.interval)
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (d *tmdb) get(ctx context.Context, endpoint string, v url.Values, out any) error {
	v.Set("language", d.language)
	if d.apiKey != "" {
		v.Set("api_key", d.apiKey)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.themoviedb.org/3/"+endpoint+"?"+v.Encode(), nil)
	if err != nil {
		return errors.New("could not build TMDB request")
	}
	req.Header.Set("Accept", "application/json")
	if d.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+d.bearer)
	}
	if err = d.wait(ctx); err != nil {
		return err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		// url.Error can include the API key and the release name.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("TMDB request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		after := resp.Header.Get("Retry-After")
		retry := time.Now().Add(time.Minute)
		if n, err := strconv.ParseUint(after, 10, 32); err == nil {
			retry = time.Now().Add(time.Duration(n) * time.Second)
		} else if t, err := http.ParseTime(after); err == nil {
			retry = t
		}
		d.mu.Lock()
		if retry.After(d.cooldown) {
			d.cooldown = retry
		}
		d.mu.Unlock()
	}
	if resp.StatusCode == http.StatusNotFound {
		return errUnknownID
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TMDB HTTP status %d", resp.StatusCode)
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, out) != nil {
		return errors.New("invalid TMDB response")
	}
	return nil
}

type title struct {
	ID            int
	Adult         bool
	Title, Name   string
	OriginalTitle string `json:"original_title"`
	OriginalName  string `json:"original_name"`
	ReleaseDate   string `json:"release_date"`
	FirstAirDate  string `json:"first_air_date"`
}

func (t title) year() int {
	date := cmp.Or(t.ReleaseDate, t.FirstAirDate)
	if len(date) < 4 {
		return 0
	}
	return number(date[:4])
}

func normalize(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsNumber(c) {
			return unicode.ToLower(c)
		}
		return -1
	}, s)
}

func (d *tmdb) search(ctx context.Context, q query) (int, error) {
	if q.id != 0 {
		return q.id, nil
	}
	if q.imdb != "" {
		var byID struct {
			Movies []title `json:"movie_results"`
			Shows  []title `json:"tv_results"`
		}
		err := d.get(ctx, "find/"+q.imdb, url.Values{"external_source": {"imdb_id"}}, &byID)
		if err != nil {
			return 0, err
		}
		hits := byID.Movies
		if q.kind == "tv" {
			hits = byID.Shows
		}
		if len(hits) == 1 && !hits[0].Adult {
			return hits[0].ID, nil
		}
		return 0, nil
	}
	needle := normalize(q.title)
	if needle == "" {
		return 0, nil
	}
	v := url.Values{"query": {q.title}, "include_adult": {"false"}}
	if q.year != 0 {
		field := "primary_release_year"
		if q.kind == "tv" {
			field = "first_air_date_year"
		}
		v.Set(field, strconv.Itoa(q.year))
	}
	var body struct{ Results []title }
	if err := d.get(ctx, "search/"+q.kind, v, &body); err != nil {
		return 0, err
	}
	id := 0
	for _, hit := range body.Results {
		if hit.Adult || hit.ID <= 0 || q.year != 0 && hit.year() != q.year {
			continue
		}
		if needle != normalize(cmp.Or(hit.Title, hit.Name)) && needle != normalize(cmp.Or(hit.OriginalTitle, hit.OriginalName)) {
			continue
		}
		if id != 0 && id != hit.ID {
			return 0, nil
		}
		id = hit.ID
	}
	return id, nil
}

func (d *tmdb) resolve(ctx context.Context, q query) (model.Media, error) {
	id, err := d.search(ctx, q)
	if id <= 0 || id > 2147483647 || err != nil {
		return model.Media{}, err
	}
	var details struct {
		title
		Overview string
		IMDBID   string `json:"imdb_id"`
		External struct {
			IMDBID string `json:"imdb_id"`
		} `json:"external_ids"`
		Poster           string `json:"poster_path"`
		Genres           []struct{ Name string }
		OriginalLanguage string `json:"original_language"`
	}
	err = d.get(ctx, q.kind+"/"+strconv.Itoa(id), url.Values{"append_to_response": {"external_ids"}}, &details)
	if err != nil {
		return model.Media{}, err
	}
	if details.ID != id {
		return model.Media{}, errors.New("TMDB returned wrong record")
	}
	if details.Adult {
		return model.Media{}, nil
	}
	m := model.Media{TMDBID: id, Title: cmp.Or(details.Title, details.Name, details.OriginalTitle, details.OriginalName),
		Year: details.year(), Overview: details.Overview}
	if imdb := cmp.Or(details.IMDBID, details.External.IMDBID); imdbID.MatchString(imdb) {
		m.IMDBID = imdb
	}
	if posterRE.MatchString(details.Poster) {
		m.PosterPath = details.Poster
	}
	if langCode.MatchString(details.OriginalLanguage) {
		m.Languages = []string{details.OriginalLanguage}
	}
	for _, genre := range details.Genres {
		if genre.Name != "" {
			m.Genres = append(m.Genres, genre.Name)
		}
	}
	return m, nil
}
