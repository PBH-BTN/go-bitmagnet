package classifier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magnetharvester/internal/model"
)

type mock func(*http.Request) (*http.Response, error)

func (m mock) RoundTrip(req *http.Request) (*http.Response, error) { return m(req) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func testTMDB(t *testing.T, handler mock, opts Options) *Engine {
	t.Helper()
	opts.Client = &http.Client{Transport: handler}
	if opts.TMDBKey == "" {
		opts.TMDBKey = "Bearer sample.token"
	}
	if opts.MinInterval == 0 {
		opts.MinInterval = time.Nanosecond
	}
	e, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestEnrichConcurrent(t *testing.T) {
	var calls atomic.Int32
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		q := req.URL.Query()
		if req.URL.Scheme != "https" || req.URL.Host != "api.themoviedb.org" || q.Get("language") != "zh-CN" || q.Has("api_key") || req.Header.Get("Authorization") != "Bearer sample.token" {
			t.Errorf("unexpected request %v", req.URL)
		}
		switch req.URL.Path {
		case "/3/search/tv":
			if q.Get("query") != "sun rise" || q.Get("first_air_date_year") != "2020" || q.Get("include_adult") != "false" {
				t.Errorf("unexpected query %s", q)
			}
			return response(200, `{"results":[{"id":1,"name":"Sun Rise","first_air_date":"1999-01-01"},{"id":9,"name":"日升","original_name":"Sun Rise","first_air_date":"2020-01-01"}]}`), nil
		case "/3/tv/9":
			if q.Get("append_to_response") != "external_ids" {
				t.Error("missing external IDs")
			}
			return response(200, `{"id":9,"name":"日升","overview":"简介","poster_path":"/poster.jpg","original_language":"en","external_ids":{"imdb_id":"tt1234567"},"genres":[{"name":"剧情"}]}`), nil
		default:
			return nil, errors.New("unexpected endpoint")
		}
	}, Options{})
	local := model.Media{Title: "Sun Rise", ContentType: "tv_show", Year: 2020, Season: 2, Languages: []string{"ja"}, Genres: []string{"Animation"}}
	var wg sync.WaitGroup
	for n := 1; n <= 30; n++ {
		wg.Go(func() {
			in := local
			in.Episode = n
			got, err := e.Enrich(t.Context(), in)
			if err != nil || got.TMDBID != 9 || got.Title != "日升" || got.Episode != n || got.Season != 2 || got.PosterPath != "/poster.jpg" || got.IMDBID != "tt1234567" || got.Overview != "简介" || !reflect.DeepEqual(got.Genres, []string{"Animation", "剧情"}) || len(got.Languages) != 1 || got.Languages[0] != "ja" {
				t.Errorf("episode %d got %+v, %v", n, got, err)
				return
			}
			got.Genres[1] = "mutated"
		})
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatalf("expected a single search and details request, got %d calls", calls.Load())
	}
}

func TestEnrichByID(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Query().Get("api_key") != key || req.Header.Get("Authorization") != "" || req.URL.Query().Has("query") {
			t.Error("unexpected query")
		}
		switch req.URL.Path {
		case "/3/find/tt1234567":
			if req.URL.Query().Get("external_source") != "imdb_id" {
				t.Error("expected IMDb lookup")
			}
			return response(200, `{"movie_results":[{"id":7}]}`), nil
		case "/3/movie/7":
			return response(200, `{"id":7,"title":"Dawn","release_date":"2015-03-23","poster_path":"https://untrusted/path.jpg","original_language":"fr","imdb_id":"tt1234567"}`), nil
		default:
			return nil, errors.New("unexpected endpoint")
		}
	}, Options{TMDBKey: key})
	for _, m := range []model.Media{{ContentType: "movie", IMDBID: "tt1234567"}, {ContentType: "movie", TMDBID: 7}} {
		got, err := e.Enrich(t.Context(), m)
		if err != nil || got.TMDBID != 7 || got.Year != 2015 || got.Title != "Dawn" || got.PosterPath != "" || !reflect.DeepEqual(got.Languages, []string{"fr"}) {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	if calls != 3 {
		t.Fatalf("got %d calls", calls)
	}
}

func TestSkipAndCacheAmbiguous(t *testing.T) {
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		return response(200, `{"results":[{"title":"North","id":1},{"title":"North","id":2}]}`), nil
	}, Options{})
	for _, kind := range []string{"xxx", "music", "other", "movie", "movie"} {
		m := model.Media{Title: "North", ContentType: kind}
		if got, err := e.Enrich(t.Context(), m); err != nil || !reflect.DeepEqual(m, got) {
			t.Fatal(got, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestBoundedCache(t *testing.T) {
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		id, _ := strconv.Atoi(strings.TrimPrefix(req.URL.Path, "/3/movie/"))
		return response(200, fmt.Sprintf(`{"id":%d}`, id)), nil
	}, Options{CacheSize: 2})
	for _, id := range []int{1, 2, 1, 3, 2} {
		if _, err := e.Enrich(t.Context(), model.Media{TMDBID: id, ContentType: "movie"}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	e.tmdb.lru.Front().Value.(*lookup).expires = time.Now().Add(-time.Second)
	if _, err := e.Enrich(t.Context(), model.Media{TMDBID: 2, ContentType: "movie"}); err != nil || calls != 5 {
		t.Fatal(calls, err)
	}
}

func TestLimitsAndCancellation(t *testing.T) {
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		return response(200, `{"results":[]}`), nil
	}, Options{MinInterval: time.Hour})
	m := model.Media{Title: "One", ContentType: "movie"}
	if _, err := e.Enrich(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	m.Title = "Two"
	if _, err := e.Enrich(ctx, m); !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestCooldown(t *testing.T) {
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		resp := response(429, "secret error")
		resp.Header.Set("Retry-After", "120")
		return resp, nil
	}, Options{})
	for range 2 {
		if _, err := e.Enrich(t.Context(), model.Media{Title: "Test", ContentType: "movie"}); err == nil {
			t.Fatal("expected rate limit")
		}
	}
	if calls != 1 || time.Until(e.tmdb.cooldown) < time.Minute {
		t.Fatal(calls, e.tmdb.cooldown)
	}
}

func TestRejectRedirectAndRedact(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	var calls int
	e := testTMDB(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "api.themoviedb.org" {
			t.Fatal("unexpected redirect")
		}
		switch calls {
		case 1:
			resp := response(302, "")
			resp.Header.Set("Location", "https://untrusted.invalid")
			return resp, nil
		case 2:
			return nil, errors.New("failed on " + req.URL.String())
		case 3:
			return response(200, strings.Repeat("x", 1<<20+1)), nil
		default:
			return response(500, key), nil
		}
	}, Options{TMDBKey: key})
	m := model.Media{ContentType: "movie", Title: "Test"}
	for range 4 {
		got, err := e.Enrich(t.Context(), m)
		if err == nil || strings.Contains(err.Error(), key) || !reflect.DeepEqual(got, m) {
			t.Fatal(got, err)
		}
	}
	if calls != 4 {
		t.Error("transient failure cached")
	}
}

func TestExplicitTransport(t *testing.T) {
	for _, client := range []*http.Client{nil, {}} {
		if _, err := New(Options{TMDBKey: "token", Client: client}); err == nil {
			t.Error("implicit transport accepted")
		}
	}
}

func TestStaleAndAdultRecordsDoNotAttach(t *testing.T) {
	for _, status := range []int{404, 200} {
		calls := 0
		e := testTMDB(t, func(*http.Request) (*http.Response, error) {
			calls++
			return response(status, `{"id":42,"adult":true,"title":"Unwanted"}`), nil
		}, Options{})
		in := model.Media{ContentType: "movie", Title: "Local title", TMDBID: 42}
		for range 2 {
			got, err := e.Enrich(t.Context(), in)
			if err != nil || !reflect.DeepEqual(got, in) {
				t.Fatal(got, err)
			}
		}
		if calls != 1 {
			t.Error("expected a cached miss")
		}
	}
}
