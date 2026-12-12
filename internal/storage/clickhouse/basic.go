package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"magnetharvester/internal/model"
	"strings"
)

// No projections or materialized views into the full catalog.
const basicSchema = `CREATE TABLE IF NOT EXISTS torrent_basic (
 scope LowCardinality(String), v1 String, v2 String, name String CODEC(ZSTD(3)), total_size UInt64,
 CONSTRAINT valid_hash CHECK length(v1) IN (0,20) AND length(v2) IN (0,32) AND length(v1)+length(v2)>0,
 INDEX idx_basic_name lowerUTF8(normalizeUTF8NFKC(name)) TYPE text(tokenizer=ngrams(2))
) ENGINE = ReplacingMergeTree ORDER BY (scope,v1,v2)`

func (c *Client) searchBasic(ctx context.Context, s model.Search) (model.Result, error) {
	out := model.Result{Items: []model.Torrent{}}
	var p predicates
	p.add("scope=?", s.Scope)
	if s.Visibility != "" && s.Visibility != "visible" && s.Visibility != "all" || s.Category != "" || s.ContentType != "" || s.Source != "" || s.Tag != "" || s.Genre != "" || s.Language != "" || s.Codec != "" || s.Resolution != "" || s.VideoSource != "" || s.IMDBID != "" || s.TMDBID != 0 || s.MinSeeders != 0 || s.Year != 0 || s.Season != 0 || s.Episode != 0 || len(s.Years) > 0 || len(s.AnyOf) > 0 {
		return out, nil
	}
	if s.MinSize != 0 {
		p.add("total_size>=?", s.MinSize)
	}
	if s.MaxSize != 0 {
		p.add("total_size<=?", s.MaxSize)
	}
	if len(s.Hashes) > 500 {
		return out, errors.New("too many hashes")
	}
	if len(s.Hashes) > 0 {
		for _, hash := range s.Hashes {
			if !isHash(hash) {
				return out, errors.New("bad hash")
			}
		}
		p.add("(v1 IN (SELECT arrayJoin(arrayMap(h -> unhex(h),?))) OR v2 IN (SELECT arrayJoin(arrayMap(h -> unhex(h),?))))", s.Hashes, s.Hashes)
	}
	q := strings.TrimSpace(s.Query)
	if isHash(q) {
		if len(q) == 40 {
			p.add("v1=unhex(?)", q)
		} else {
			p.add("v2=unhex(?)", q)
		}
	} else {
		for i, part := range strings.Split(q, "\"") {
			terms := strings.Fields(part)
			if i%2 == 1 {
				terms = []string{strings.TrimSpace(part)}
			}
			for _, term := range terms {
				if term == "" {
					continue
				}
				op := " LIKE "
				if i%2 == 0 && strings.HasPrefix(term, "-") && len(term) > 1 {
					op = " NOT LIKE "
					term = term[1:]
				}
				escaped := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(term)
				p.add("lowerUTF8(normalizeUTF8NFKC(name))"+op+"lowerUTF8(normalizeUTF8NFKC(?))", "%"+escaped+"%")
			}
		}
	}
	order := map[string]string{"size_desc": "total_size DESC,", "size_asc": "total_size ASC,", "name": "name ASC,", "name_desc": "name DESC,"}[s.Sort]
	from := " FROM torrent_basic FINAL WHERE " + p.sql()
	cols := "lower(hex(v1)),lower(hex(v2)),name,total_size"
	if s.Facets {
		cols += ",count() OVER ()"
	}
	rows, err := c.conn.Query(ctx, "SELECT "+cols+from+fmt.Sprintf(" ORDER BY %sv1,v2 LIMIT %d OFFSET %d", order, s.Limit+1, s.Offset)+querySettings, p.args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Items) == s.Limit {
			out.HasMore = true
			break
		}
		t := model.Torrent{Scope: s.Scope}
		dst := []any{&t.V1, &t.V2, &t.Name, &t.TotalSize}
		if s.Facets {
			dst = append(dst, &out.Total)
		}
		if err = rows.Scan(dst...); err != nil {
			return out, err
		}
		out.Items = append(out.Items, t.Basic().Torrent())
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if s.Facets && len(out.Items) == 0 && s.Offset > 0 {
		rows.Close()
		err = c.conn.QueryRow(ctx, "SELECT count()"+from+querySettings, p.args...).Scan(&out.Total)
	}
	return out, err
}
