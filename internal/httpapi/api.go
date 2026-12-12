// Package httpapi exposes a shared, bounded catalog API and an embedded Web UI.
package httpapi

import (
	"context"
	"crypto/subtle"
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

//go:embed web/dist
var site embed.FS

type api struct {
	backend Backend
	token   string
}

// NewMetrics serves only the process probes and Prometheus metrics.
func NewMetrics(backend Backend, token string) http.Handler {
	a := api{backend, token}
	mux := http.NewServeMux()
	a.probes(mux)
	return mux
}

func New(backend Backend, token string) http.Handler {
	a := api{backend, token}
	mux := http.NewServeMux()
	a.probes(mux)
	mux.HandleFunc("GET /api/status", a.auth(func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, backend.Stats())
	}))
	mux.HandleFunc("GET /api/search", a.auth(a.search))
	mux.HandleFunc("GET /api/torrents/{hash}", a.auth(a.detail))
	mux.HandleFunc("POST /api/import", a.auth(a.upload))
	mux.HandleFunc("POST /import", a.auth(a.upload))
	mux.HandleFunc("GET /torznab", a.auth(a.torznab))
	mux.HandleFunc("GET /torznab/api", a.auth(a.torznab))
	mux.HandleFunc("POST /graphql", a.auth(a.graphql()))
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

func (a api) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.token != "" {
			credential := r.Header.Get("X-API-Key")
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				credential = bearer
			}
			torznab := strings.HasPrefix(r.URL.Path, "/torznab")
			if torznab && credential == "" {
				credential = r.URL.Query().Get("apikey")
			}
			if subtle.ConstantTimeCompare([]byte(a.token), []byte(credential)) != 1 {
				if torznab {
					xmlError(w, 100, "Incorrect API key")
					return
				}
				w.Header().Set("WWW-Authenticate", `Bearer realm="MagnetHarvester"`)
				problem(w, 401, "请提供正确的 API 令牌")
				return
			}
		}
		next(w, r)
	}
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
	p.Category = q.Get("category")
	switch p.Category {
	case "", "video", "audio", "book", "software", "image", "other":
	default:
		return p, errors.New("未知分类")
	}
	p.Sort = q.Get("sort")
	switch p.Sort {
	case "":
		p.Sort = "latest"
	case "latest", "name", "size_desc", "size_asc":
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
	respond(w, 200, t)
}
