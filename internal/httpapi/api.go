// Package httpapi exposes a shared, bounded catalog API and an embedded Web UI.
package httpapi

import (
	"context"

	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

type Backend interface {
	Search(context.Context, model.Search) (model.Result, error)
	Detail(ctx context.Context, scope, hash string) (model.Torrent, error)
	Import(context.Context, model.Import) error
	Stats() model.Stats
}

type manager interface {
	Manage(context.Context, model.Change) (int, error)
}

//go:embed web/dist
var site embed.FS

type api struct {
	backend Backend
	access  *access
}

// NewMetrics serves only the process probes and Prometheus metrics.
func NewMetrics(backend Backend, token string) http.Handler {
	return NewMetricsWithAuth(backend, AuthConfig{Token: token})
}
func NewMetricsWithAuth(backend Backend, cfg AuthConfig) http.Handler {
	a := api{backend, newAccess(cfg)}
	mux := http.NewServeMux()
	a.probes(mux)
	return mux
}

func New(backend Backend, token string) http.Handler {
	return NewWithAuth(backend, AuthConfig{Token: token})
}
func NewWithAuth(backend Backend, cfg AuthConfig) http.Handler {
	a := api{backend, newAccess(cfg)}
	mux := http.NewServeMux()
	a.probes(mux)
	mux.HandleFunc("GET /api/status", a.auth(func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, backend.Stats())
	}))
	mux.HandleFunc("GET /api/search", a.auth(a.search))
	mux.HandleFunc("/api/session", a.sessionHandler)
	mux.HandleFunc("GET /api/export", a.auth(a.export))
	mux.HandleFunc("POST /api/manage", a.auth(a.manage))
	mux.HandleFunc("GET /api/jobs", a.auth(a.jobAPI))
	mux.HandleFunc("POST /api/jobs/reprocess", a.auth(a.jobAPI))
	mux.HandleFunc("POST /api/jobs/purge", a.auth(a.jobAPI))
	mux.HandleFunc("GET /api/metrics/torrents", a.auth(a.jobAPI))
	mux.HandleFunc("GET /api/metrics/queue", a.auth(a.jobAPI))
	mux.HandleFunc("GET /api/torrents/{hash}", a.auth(a.detail))
	mux.HandleFunc("POST /api/import", a.auth(a.upload))
	mux.HandleFunc("POST /import", a.auth(a.upload))
	mux.HandleFunc("GET /torznab", a.auth(a.torznab))
	mux.HandleFunc("GET /torznab/api", a.auth(a.torznab))
	mux.HandleFunc("POST /graphql", a.auth(a.graphql()))
	mux.Handle("GET /graphql", http.RedirectHandler("/#graphql", http.StatusFound))
	mux.Handle("GET /webui", http.RedirectHandler("/", http.StatusFound))
	mux.Handle("GET /webui/", http.RedirectHandler("/", http.StatusFound))
	if cfg.Pprof && cfg.Enabled() {
		a.profiling(mux)
	}
	dist, err := fs.Sub(site, "web/dist")
	if err != nil {
		panic(err)
	}
	assets := http.FileServerFS(dist)
	mux.Handle("GET /{$}", assets)
	mux.HandleFunc("GET /assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "licenses.txt" {
			w.Header().Set("Cache-Control", "public,max-age=31536000,immutable")
		}
		assets.ServeHTTP(w, r)
	})
	safe := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'; form-action 'self'; img-src 'self' data:")
		w.Header().Set("Cache-Control", "no-store")
		safe.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"error": msg})
}

func readScope(s string) (string, error) {
	if s == "" {
		return "public", nil
	}
	if s != "public" && s != "i2p" {
		return "", errors.New("网络范围须为 public 或 i2p")
	}
	return s, nil
}

func validHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func searchArgs(q url.Values) (model.Search, error) {
	var p model.Search
	var err error
	if p.Scope, err = readScope(q.Get("scope")); err != nil {
		return p, err
	}
	p.Query = strings.TrimSpace(q.Get("q"))
	if len(p.Query) > 1024 {
		return p, errors.New("搜索词不能超过 1024 字节")
	}
	if err = advancedArgs(q, &p); err != nil {
		return p, err
	}
	p.Sort = q.Get("sort")
	switch p.Sort {
	case "":
		p.Sort = "latest"
	case "latest", "name", "size_desc", "size_asc", "seeders", "leechers", "files_desc", "oldest":
	default:
		return p, errors.New("不支持的排序方式")
	}
	p.Limit = 25
	if raw := q.Get("limit"); raw != "" {
		if p.Limit, err = strconv.Atoi(raw); err != nil || p.Limit < 1 || p.Limit > 100 {
			return p, errors.New("limit 应为 1 到 100 之间的整数")
		}
	}
	if raw := q.Get("offset"); raw != "" {
		if p.Offset, err = strconv.Atoi(raw); err != nil || p.Offset < 0 || p.Offset > 100000 {
			return p, errors.New("offset 应为 0 到 100000 之间的整数")
		}
	}
	if raw := q.Get("min_size"); raw != "" {
		if p.MinSize, err = strconv.ParseUint(raw, 10, 64); err != nil {
			return p, errors.New("min_size 应为非负字节数")
		}
	}
	if raw := q.Get("max_size"); raw != "" {
		if p.MaxSize, err = strconv.ParseUint(raw, 10, 64); err != nil || (p.MaxSize != 0 && p.MaxSize < p.MinSize) {
			return p, errors.New("max_size 应大于或等于 min_size")
		}
	}
	return p, nil
}

func (a api) search(w http.ResponseWriter, r *http.Request) {
	params, err := searchArgs(r.URL.Query())
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := a.backend.Search(ctx, params)
	if err != nil {
		problem(w, 503, "索引查询暂不可用，请稍后重试")
		return
	}
	if res.Items == nil {
		res.Items = []model.Torrent{}
	}
	if a.backend.Stats().Mode == "basic" {
		items := make([]model.Basic, len(res.Items))
		for i, t := range res.Items {
			items[i] = t.Basic()
		}
		respond(w, 200, map[string]any{"items": items, "has_more": res.HasMore, "total": res.Total})
		return
	}
	respond(w, 200, res)
}

func (a api) detail(w http.ResponseWriter, r *http.Request) {
	scope, err := readScope(r.URL.Query().Get("scope"))
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	hash := strings.ToLower(r.PathValue("hash"))
	if !validHash(hash) {
		problem(w, 400, "请输入完整的十六进制哈希")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	t, err := a.backend.Detail(ctx, scope, hash)
	if errors.Is(err, model.ErrNotFound) {
		problem(w, 404, "找不到此种子")
		return
	}
	if err != nil {
		problem(w, 503, "详情查询暂不可用，请稍后重试")
		return
	}
	if a.backend.Stats().Mode == "basic" {
		respond(w, 200, t.Basic())
		return
	}
	respond(w, 200, t)
}
