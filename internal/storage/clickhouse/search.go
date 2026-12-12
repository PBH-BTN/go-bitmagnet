package clickhouse

import (
	"context"
	"encoding/hex"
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
	r, err := c.search(ctx, model.Search{Scope: scope, Query: hash, Limit: 2}, true)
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

func (c *Client) Search(ctx context.Context, s model.Search) (model.Result, error) {
	return c.search(ctx, s, false)
}

func (c *Client) search(ctx context.Context, s model.Search, detail bool) (model.Result, error) {
	out := model.Result{Items: []model.Torrent{}}
	if s.Scope == "" {
		s.Scope = "public"
	}
	if s.Limit <= 0 {
		s.Limit = 50
	}
	if s.Limit > 500 || s.Offset < 0 || s.Offset > 1000000 || len(s.Query) > 1024 {
		return out, errors.New("invalid search bounds")
	}
	args := []any{s.Scope}
	where := []string{"scope=?"}
	add := func(q string, v ...any) { where = append(where, q); args = append(args, v...) }
	q := strings.TrimSpace(s.Query)
	if isHash(q) {
		if len(q) == 64 {
			add("torrent_id=unhex(?)", q)
		} else {
			add("torrent_id IN (SELECT torrent_id FROM torrent_alias_v1 WHERE scope=? AND v1_digest=unhex(?))", s.Scope, q)
		}
	} else {
		// Preserve quoted phrases while splitting unquoted search terms.
		parts := strings.Split(q, "\"")
		for i, part := range parts {
			terms := strings.Fields(part)
			if i%2 == 1 {
				terms = []string{strings.TrimSpace(part)}
			}
			for _, term := range terms {
				if term == "" {
					continue
				}
				escaped := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(term)
				add("name_query LIKE lowerUTF8(normalizeUTF8NFKC(?))", "%"+escaped+"%")
			}
		}
	}
	if s.Category != "" {
		add("category IN (?)", strings.Split(s.Category, ","))
	}
	if s.MinSize != 0 {
		add("total_size>=?", s.MinSize)
	}
	if s.MaxSize != 0 {
		add("total_size<=?", s.MaxSize)
	}
	order := "last_at DESC"
	switch s.Sort {
	case "size_desc":
		order = "total_size DESC"
	case "size_asc":
		order = "total_size ASC"
	case "name":
		order = "name ASC"
	case "latest", "":
	default:
		return out, errors.New("invalid sort")
	}
	cols := ""
	if detail {
		cols = ", paths, sizes"
	}
	// Merge versions *before* LIMIT. Restrict observation scans to the single
	// key on detail pages; no per-item hydration round trips.
	seenFilter := "scope=?"
	seenArgs := []any{s.Scope}
	if isHash(q) {
		seenFilter += " AND " + where[1]
		if len(q) == 64 {
			seenArgs = append(seenArgs, q)
		} else {
			seenArgs = append(seenArgs, s.Scope, q)
		}
	}
	sql := fmt.Sprintf(`SELECT lower(hex(torrent_id)),lower(hex(v1)),has_v2,name,category,total_size,file_count,is_private,
 first_at,last_at,src,observed_at,sd,lc%s FROM
 (SELECT torrent_id,v1,has_v2,name,category,total_size,file_count,is_private%s
  FROM torrent_meta FINAL WHERE %s) AS m
 LEFT JOIN (SELECT torrent_id,min(first_seen) AS first_at,max(last_seen) AS last_at,
 argMax(source,last_seen) AS src FROM torrent_seen WHERE %s GROUP BY torrent_id) AS s USING (torrent_id)
 LEFT JOIN (SELECT torrent_id,max(observed) AS observed_at,argMax(seeders,observed) AS sd,
 argMax(leechers,observed) AS lc FROM torrent_health WHERE %s GROUP BY torrent_id) AS h USING (torrent_id)
 ORDER BY %s, torrent_id ASC LIMIT %d OFFSET %d SETTINGS max_execution_time=20,join_use_nulls=0`, cols, cols, strings.Join(where, " AND "), seenFilter, seenFilter, order, s.Limit+1, s.Offset)
	args = append(args, seenArgs...)
	args = append(args, seenArgs...)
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
		var v2, priv uint8
		var sd, lc uint32
		var at time.Time
		var paths []string
		var sizes []uint64
		dst := []any{&t.ID, &t.V1, &v2, &t.Name, &t.Category, &t.TotalSize, &t.FileCount, &priv, &t.FirstSeen, &t.LastSeen, &t.Source, &at, &sd, &lc}
		if detail {
			dst = append(dst, &paths, &sizes)
		}
		if err = rows.Scan(dst...); err != nil {
			return out, err
		}
		if v2 != 0 {
			t.V2 = t.ID
		}
		t.Private = priv != 0
		if at.UnixMilli() > 0 {
			t.Seeders = &sd
			t.Leechers = &lc
		}
		for i, path := range paths {
			t.Files = append(t.Files, model.File{Path: path, Size: sizes[i]})
		}
		out.Items = append(out.Items, t)
	}
	return out, rows.Err()
}
