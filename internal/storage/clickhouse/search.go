package clickhouse

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

func (c *Client) Detail(ctx context.Context, scope, hash string) (model.Torrent, error) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !isHash(hash) {
		return model.Torrent{}, model.ErrNotFound
	}
	r, err := c.Search(ctx, model.Search{Scope: scope, Query: hash, Limit: 2, IncludeFiles: true})
	if err != nil {
		return model.Torrent{}, err
	}
	if len(r.Items) == 0 {
		return model.Torrent{}, model.ErrNotFound
	}
	if len(r.Items) != 1 {
		return model.Torrent{}, errors.New("ambiguous hash")
	}
	return r.Items[0], nil
}
func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

type predicates struct {
	parts []string
	args  []any
}

func (p *predicates) add(sql string, args ...any) {
	p.parts = append(p.parts, sql)
	p.args = append(p.args, args...)
}
func (p *predicates) sql() string {
	if len(p.parts) == 0 {
		return "1"
	}
	return strings.Join(p.parts, " AND ")
}
func (p *predicates) choice(column, raw string) {
	if raw != "" {
		p.add(column+" IN (?)", strings.Split(raw, ","))
	}
}

// Restrict each side of the joins to the same selected keys for detail,
// management and GraphQL hash lists. Hash values are always bound parameters.
func keys(s model.Search) (predicates, error) {
	var p predicates
	p.add("scope=?", s.Scope)
	if s.AfterID != "" {
		p.add("torrent_id>unhex(?)", s.AfterID)
	}
	hashes := s.Hashes
	if q := strings.TrimSpace(s.Query); isHash(q) {
		if len(hashes) > 0 {
			return p, errors.New("overlapping hash filters")
		}
		hashes = []string{q}
	}
	if len(hashes) > 0 {
		if len(hashes) > 500 {
			return p, errors.New("too many hashes")
		}
		var ids, aliases []string
		for _, h := range hashes {
			if !isHash(h) {
				return p, errors.New("invalid hash")
			}
			if len(h) == 64 {
				ids = append(ids, h)
			} else {
				aliases = append(aliases, h)
			}
		}
		var union []string
		var args []any
		if len(ids) > 0 {
			union = append(union, "torrent_id IN (SELECT arrayJoin(arrayMap(h -> unhex(h),?)))")
			args = append(args, ids)
		}
		if len(aliases) > 0 {
			union = append(union, "torrent_id IN (SELECT torrent_id FROM torrent_alias_v1 WHERE scope=? AND v1_digest IN (SELECT arrayJoin(arrayMap(h -> unhex(h),?))))")
			args = append(args, s.Scope, aliases)
			union = append(union, "torrent_id IN (SELECT torrent_id FROM torrent_imported FINAL WHERE scope=? AND v1 IN (SELECT arrayJoin(arrayMap(h -> unhex(h),?))))")
			args = append(args, s.Scope, aliases)
		}
		p.add("("+strings.Join(union, " OR ")+")", args...)
	}
	return p, nil
}

func searchPlan(s model.Search) (string, []any, error) {
	key, err := keys(s)
	if err != nil {
		return "", nil, err
	}
	var p predicates
	switch s.Visibility {
	case "", "visible":
		p.add("hidden=0 AND blocked=0")
	case "hidden":
		p.add("hidden=1 AND blocked=0")
	case "blocked":
		p.add("blocked=1")
	case "all":
	default:
		return "", nil, errors.New("unknown visibility")
	}
	if s.PublicOnly {
		p.add("is_private=0 AND hidden=0 AND blocked=0")
	}
	if s.Unclassified {
		p.add("media.content_type=''")
	}
	if len(s.ContentTypes) > 0 {
		p.add("media.content_type IN (?)", s.ContentTypes)
	}
	if !s.CreatedBefore.IsZero() {
		p.add("first_at<=fromUnixTimestamp64Milli(?)", s.CreatedBefore.UnixMilli())
	}
	if s.EnrichBefore != 0 {
		p.add("enriched_at<?", s.EnrichBefore)
	}
	if s.MinSize != 0 {
		p.add("total_size>=?", s.MinSize)
	}
	if s.MaxSize != 0 {
		p.add("total_size<=?", s.MaxSize)
	}
	if s.MinSeeders > 0 {
		p.add("sd>=?", s.MinSeeders)
	}
	p.choice("category", s.Category)
	p.choice("media.content_type", s.ContentType)
	p.choice("media.resolution", s.Resolution)
	p.choice("media.codec", s.Codec)
	p.choice("media.video_source", s.VideoSource)
	p.choice("media.imdb_id", s.IMDBID)
	if len(s.Years) > 0 {
		p.add("media.year IN (?)", s.Years)
	}
	for _, v := range []struct {
		k string
		n int
	}{{"year", s.Year}, {"season", s.Season}, {"episode", s.Episode}, {"tmdb_id", s.TMDBID}} {
		if v.n != 0 {
			p.add("media."+v.k+"=?", v.n)
		}
	}
	for _, v := range []struct{ k, raw string }{{"tags", s.Tag}, {"media.languages", s.Language}, {"media.genres", s.Genre}, {"sources", s.Source}} {
		if v.raw != "" {
			fn := "hasAny"
			if v.k == "tags" && s.TagAll || v.k == "sources" && s.SourceAll || v.k == "media.genres" && s.GenreAll {
				fn = "hasAll"
			}
			p.add(fn+"("+v.k+",?)", strings.Split(v.raw, ","))
		}
	}
	if len(s.AnyOf) > 0 {
		if len(s.AnyOf) > 64 {
			return "", nil, errors.New("too many alternatives")
		}
		var alternatives []string
		var args []any
		for _, f := range s.AnyOf {
			var group predicates
			group.choice("media.content_type", f.ContentType)
			group.choice("category", f.Category)
			group.choice("media.resolution", f.Resolution)
			if f.Video3D {
				group.add("match(replaceAll(name,'_',' '),?)", `(?i)\b3d(?:sbs|ou)?\b`)
			}
			alternatives = append(alternatives, "("+group.sql()+")")
			args = append(args, group.args...)
		}
		p.add("("+strings.Join(alternatives, " OR ")+")", args...)
	}
	q := strings.TrimSpace(s.Query)
	if !isHash(q) && q != "" {
		if e := p.text(q, false, s.Files); e != nil {
			return "", nil, e
		}
	}
	fileCols := ""
	if s.IncludeFiles || s.Files {
		fileCols = ",paths,sizes"
	}
	// Materialize the winning row of every versioned stream before applying mutable filters.
	// PREWHERE on an old edit would resurrect hidden entries.
	common := fmt.Sprintf(` FROM (
 SELECT torrent_id,v1,has_v2,name,name_query,base_category,unverified,
  if(revision=0,base_category,edited_category) AS category,
  if(revision=0,base_media,edited_media) AS media,
  total_size,file_count,is_private,first_at,last_at,src,sources,observed_at,sd,lc,retained,
  revision,if(revision=0,initial_tags,edited_tags) AS tags,hidden,blocked,
  if(revision=0,initial_enriched_at,edited_enriched_at) AS enriched_at%[2]s
 FROM (SELECT torrent_id,v1,has_v2,name,name_query,category AS base_category,media AS base_media,
 total_size,file_count,is_private,retained,initial_tags,initial_enriched_at,toUInt8(0) AS unverified%[2]s FROM torrent_meta FINAL WHERE %[1]s
 UNION ALL SELECT torrent_id,v1,has_v2,name,name_query,category,media,total_size,file_count,is_private,retained,initial_tags,initial_enriched_at,toUInt8(1)%[2]s
 FROM torrent_imported FINAL WHERE %[1]s
 AND torrent_id NOT IN (SELECT torrent_id FROM torrent_meta WHERE scope=? AND torrent_id IN (SELECT torrent_id FROM torrent_imported WHERE scope=?))
 AND v1 NOT IN (SELECT v1_digest FROM torrent_alias_v1 WHERE scope=? AND v1_digest IN (SELECT v1 FROM torrent_imported WHERE scope=? AND length(v1)=20))) AS m
 LEFT JOIN (SELECT torrent_id,revision,tags AS edited_tags,hidden,blocked,edited_category,edited_media,enriched_at AS edited_enriched_at
   FROM torrent_edits FINAL WHERE %[1]s) AS e USING(torrent_id)
 LEFT JOIN (SELECT torrent_id,min(first_seen) AS first_at,max(last_seen) AS last_at,
   argMax(source,last_seen) AS src,groupUniqArray(source) AS sources FROM torrent_seen WHERE %[1]s GROUP BY torrent_id) AS s USING(torrent_id)
 LEFT JOIN (SELECT torrent_id,max(observed) AS observed_at,argMax(seeders,observed) AS sd,
   argMax(leechers,observed) AS lc FROM torrent_health WHERE %[1]s GROUP BY torrent_id) AS h USING(torrent_id)
 ) AS catalog WHERE %[3]s`, key.sql(), fileCols, p.sql())
	var args []any
	args = append(args, key.args...)
	args = append(args, key.args...)
	args = append(args, s.Scope, s.Scope, s.Scope, s.Scope)
	for range 3 {
		args = append(args, key.args...)
	}
	return common, append(args, p.args...), nil
}

const querySettings = " SETTINGS max_execution_time=20,join_use_nulls=0,optimize_move_to_prewhere_if_final=0"

func (c *Client) Search(ctx context.Context, s model.Search) (model.Result, error) {
	out := model.Result{Items: []model.Torrent{}}
	if s.Scope == "" {
		s.Scope = "public"
	}
	if s.Limit <= 0 {
		s.Limit = 50
	}
	if s.Limit > 10000 || s.Offset < 0 || s.Offset > 1000000 || len(s.Query) > 1024 {
		return out, errors.New("invalid search bounds")
	}
	if c.basic {
		return c.searchBasic(ctx, s)
	}
	order := map[string]string{
		"": "last_at DESC", "latest": "last_at DESC", "oldest": "first_at ASC", "name": "name ASC",
		"size_desc": "total_size DESC", "size_asc": "total_size ASC", "seeders": "sd DESC", "leechers": "lc DESC",
		"files_desc": "file_count DESC", "id": "torrent_id ASC", "published": "first_at DESC", "updated_asc": "last_at ASC",
		"name_desc": "name DESC", "seeders_asc": "sd ASC", "leechers_asc": "lc ASC", "files_asc": "file_count ASC", "id_desc": "torrent_id DESC",
	}[s.Sort]
	if order == "" {
		return out, errors.New("invalid sort")
	}
	if s.Sort != "id" && s.Sort != "id_desc" {
		order += ",torrent_id ASC"
	}
	common, args, err := searchPlan(s)
	if err != nil {
		return out, err
	}
	cols := ""
	if s.IncludeFiles {
		cols = ",paths,sizes"
	}
	sql := `SELECT lower(hex(torrent_id)),lower(hex(v1)),has_v2,name,category,total_size,file_count,is_private,
 first_at,last_at,src,observed_at,sd,lc,base_category,toJSONString(media),revision,tags,hidden,blocked,enriched_at,sources,retained>0,unverified` +
		cols + common + fmt.Sprintf(" ORDER BY %s LIMIT %d OFFSET %d", order, s.Limit+1, s.Offset) + querySettings
	rows, err := c.conn.Query(ctx, sql, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Items) == s.Limit {
			out.HasMore = true
			break
		}
		t := model.Torrent{Scope: s.Scope, Files: []model.File{}}
		var v2, priv, hidden, blocked uint8
		var sd, lc uint32
		var at time.Time
		var paths []string
		var sizes []uint64
		var media string
		dst := []any{&t.ID, &t.V1, &v2, &t.Name, &t.Category, &t.TotalSize, &t.FileCount, &priv, &t.FirstSeen, &t.LastSeen, &t.Source, &at, &sd, &lc, &t.BaseCategory, &media, &t.Revision, &t.Tags, &hidden, &blocked, &t.EnrichedAt}
		dst = append(dst, &t.Sources, &t.HasFilesInfo, &t.Unverified)
		if s.IncludeFiles {
			dst = append(dst, &paths, &sizes)
		}
		if err = rows.Scan(dst...); err != nil {
			return out, err
		}
		if err = json.Unmarshal([]byte(media), &t.Media); err != nil {
			return out, err
		}
		if v2 != 0 {
			t.V2 = t.ID
		}
		t.Private = priv != 0
		t.Hidden = hidden != 0
		t.Blocked = blocked != 0
		if at.UnixMilli() > 0 {
			t.Seeders = &sd
			t.Leechers = &lc
		}
		for i, path := range paths {
			t.Files = append(t.Files, model.File{Path: path, Size: sizes[i]})
		}
		out.Items = append(out.Items, t)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	if s.Facets {
		err = c.facets(ctx, common, args, &out)
	}
	return out, err
}

// A single additional aggregation serves all selected facets, independent of
// page size. Bound both the label count per facet and the response payload.
func (c *Client) facets(ctx context.Context, common string, args []any, out *model.Result) error {
	sql := `SELECT facet.1 AS k,facet.2 AS value,count() AS n FROM (
  SELECT arrayJoin(arrayConcat(
   [('total','*'),('category',toString(category)),('content_type',media.content_type),
   ('resolution',media.resolution),('codec',media.codec),('video_source',media.video_source),
   ('year',if(media.year=0,'',toString(media.year)))],
   arrayMap(x -> ('source',toString(x)),sources),
   arrayMap(x -> ('language',x),arrayDistinct(media.languages)),
   arrayMap(x -> ('genre',x),arrayDistinct(media.genres)),
   arrayMap(x -> ('tag',x),arrayDistinct(tags))
  )) AS facet` + common + `) WHERE facet.2!='' GROUP BY k,value ORDER BY k,n DESC,value LIMIT 100 BY k` + querySettings
	rows, err := c.conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Facets = make(map[string][]model.Bucket)
	for rows.Next() {
		var key string
		var b model.Bucket
		if err = rows.Scan(&key, &b.Value, &b.Count); err != nil {
			return err
		}
		if key == "total" {
			out.Total = b.Count
		} else {
			out.Facets[key] = append(out.Facets[key], b)
		}
	}
	return rows.Err()
}
