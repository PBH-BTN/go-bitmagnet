package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"magnetharvester/internal/model"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func advancedArgs(q url.Values, p *model.Search) error {
	for key, field := range map[string]*string{"category": &p.Category, "content_type": &p.ContentType, "source": &p.Source, "tag": &p.Tag, "language": &p.Language, "genre": &p.Genre, "resolution": &p.Resolution, "codec": &p.Codec, "imdb_id": &p.IMDBID, "video_source": &p.VideoSource} {
		raw := strings.Join(q[key], ",")
		if raw == "" {
			continue
		}
		values := strings.Split(raw, ",")
		if len(raw) > 4096 || len(values) > 64 {
			return errors.New("筛选项过多")
		}
		for i, v := range values {
			v = strings.TrimSpace(v)
			if v == "" || len(v) > 256 || strings.ContainsAny(v, "\x00\n\r") || key == "category" && !model.ValidCategory(v) || key == "content_type" && !model.ValidContentType(v) {
				return errors.New("无效的筛选项 " + key)
			}
			values[i] = v
		}
		*field = strings.Join(values, ",")
	}
	for key, field := range map[string]*int{"year": &p.Year, "season": &p.Season, "episode": &p.Episode, "tmdb_id": &p.TMDBID, "min_seeders": &p.MinSeeders} {
		if raw := q.Get(key); raw != "" {
			v, err := strconv.ParseUint(raw, 10, 31)
			if err != nil {
				return errors.New("数值筛选无效 " + key)
			}
			*field = int(v)
		}
	}
	for key, field := range map[string]*bool{"facets": &p.Facets, "files": &p.Files, "tag_all": &p.TagAll} {
		if raw := q.Get(key); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				return errors.New("布尔筛选无效 " + key)
			}
			*field = v
		}
	}
	p.Visibility = q.Get("visibility")
	switch p.Visibility {
	case "", "visible", "hidden", "blocked", "all":
		return nil
	}
	return errors.New("未知的可见范围")
}

func (a api) manage(w http.ResponseWriter, r *http.Request) {
	if a.backend.Stats().Mode == "basic" {
		problem(w, 403, "基本模式不支持管理操作")
		return
	}
	svc, ok := a.backend.(manager)
	if !ok {
		problem(w, 501, "未启用管理功能")
		return
	}
	var change model.Change
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || change.Validate() != nil {
		problem(w, 400, "请检查操作类型、索引 ID 和标签")
		return
	}
	timeout := 30 * time.Second
	if change.Action == "delete" || change.Action == "reclassify" {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	n, err := svc.Manage(ctx, change)
	switch {
	case errors.Is(err, model.ErrNotFound):
		problem(w, 404, "部分记录不存在，请刷新索引")
	case errors.Is(err, model.ErrInvalid):
		problem(w, 400, "管理参数或标签数量超出限制")
	case err != nil:
		problem(w, 503, "修改未确认，请刷新后重试")
	default:
		respond(w, 200, map[string]int{"updated": n})
	}
}

// Export the chosen scope in the bitmagnet importer format. Never use the
// internal SHA-256 of a v1-only record as a BitTorrent hash.
func (a api) export(w http.ResponseWriter, r *http.Request) {
	p, err := searchArgs(r.URL.Query())
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	p.Limit, p.Offset, p.Facets = 10000, 0, false
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := a.backend.Search(ctx, p)
	if err != nil {
		problem(w, 503, "暂时无法导出")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="magnet-harvester.ndjson"`)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Has-More", strconv.FormatBool(result.HasMore))
	encoder := json.NewEncoder(w)
	basic := a.backend.Stats().Mode == "basic"
	for _, t := range result.Items {
		hash := t.V1
		if hash == "" {
			hash = t.V2
		}
		row := map[string]any{"infoHash": hash, "name": t.Name, "size": t.TotalSize, "private": t.Private, "source": t.Source, "scope": t.Scope, "tags": t.Tags, "contentType": t.ContentType, "title": t.Title, "releaseYear": t.Year, "videoResolution": t.Resolution, "videoSource": t.VideoSource, "videoCodec": t.Codec, "releaseGroup": t.ReleaseGroup, "season": t.Season, "episode": t.Episode, "tmdbId": t.TMDBID, "imdbId": t.IMDBID, "languages": t.Languages, "genres": t.Genres}
		if !t.FirstSeen.IsZero() {
			row["publishedAt"] = t.FirstSeen
		}
		if t.V2 != "" {
			row["infoHashV2"] = t.V2
		}
		if basic {
			row = map[string]any{"infoHash": hash, "name": t.Name, "size": t.TotalSize, "scope": t.Scope}
			if t.V2 != "" && t.V1 != "" {
				row["infoHashV2"] = t.V2
			}
		}
		if err := encoder.Encode(row); err != nil {
			return
		}
	}
}
