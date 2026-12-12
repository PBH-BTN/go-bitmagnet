package clickhouse

import (
	"context"
	"fmt"
	"strings"

	"magnetharvester/internal/model"
)

// Delete performs one synchronous mutation per affected table for a whole
// selection. Keep the metadata row and its visibility controls until the other
// data is gone, so an interrupted request can be retried by internal ID.
func (c *Client) Delete(ctx context.Context, rows []model.Torrent) error {
	if c.basic || len(rows) == 0 || len(rows) > 500 {
		return model.ErrInvalid
	}
	scope := rows[0].Scope
	if scope != "public" && scope != "i2p" {
		return model.ErrInvalid
	}
	ids := make([]string, 0, len(rows))
	var hints []string
	for _, row := range rows {
		if row.Scope != scope || len(row.ID) != 64 || !isHash(row.ID) {
			return model.ErrInvalid
		}
		ids = append(ids, strings.ToLower(row.ID))
		for _, h := range []string{row.V1, row.V2} {
			if h != "" {
				if !isHash(h) {
					return model.ErrInvalid
				}
				hints = append(hints, strings.ToLower(h))
			}
		}
	}
	for _, table := range []string{"torrent_health", "torrent_seen", "torrent_hints", "torrent_imported", "torrent_alias_v1", "torrent_meta", "torrent_edits"} {
		condition := "lower(hex(torrent_id)) IN (?)"
		values := ids
		if table == "torrent_hints" {
			if len(hints) == 0 {
				continue
			}
			condition = "hash IN (?)"
			values = hints
		}
		args := []any{scope, values}
		if table == "torrent_imported" && len(hints) > 0 {
			condition = "(" + condition + " OR lower(hex(v1)) IN (?))"
			args = append(args, hints)
		}
		query := "ALTER TABLE " + table + " DELETE WHERE scope=? AND " + condition + " SETTINGS mutations_sync=1"
		if err := c.conn.Exec(ctx, query, args...); err != nil {
			return fmt.Errorf("remove from %s: %w", table, err)
		}
	}
	return nil
}

// Match upstream source metrics: count each torrent/source at its latest
// observation, marked updated only if first and last are over an hour apart.
func (c *Client) TorrentMetrics(ctx context.Context, q model.MetricQuery) ([]model.TorrentBucket, error) {
	if c.basic {
		return nil, model.ErrInvalid
	}
	if _, err := q.Normalize(); err != nil {
		return nil, err
	}
	var p predicates
	p.add("scope=?", q.Scope)
	if len(q.Sources) > 0 {
		p.add("source IN (?)", q.Sources)
	}
	p.add("torrent_id IN (SELECT torrent_id FROM torrent_meta WHERE scope=? UNION ALL SELECT torrent_id FROM torrent_imported FINAL WHERE scope=? AND v1 NOT IN (SELECT v1_digest FROM torrent_alias_v1 WHERE scope=? AND v1_digest IN (SELECT v1 FROM torrent_imported WHERE scope=? AND length(v1)=20)))", q.Scope, q.Scope, q.Scope, q.Scope)
	p.add("torrent_id NOT IN (SELECT torrent_id FROM torrent_edits FINAL WHERE scope=? AND (hidden=1 OR blocked=1))", q.Scope)
	sql := `SELECT source, dateTrunc('` + q.BucketDuration + `',last_at,'UTC') AS bucket,
        toUInt8(last_at>first_at+INTERVAL 1 HOUR) AS updated,count()
        FROM (SELECT torrent_id,source,min(first_seen) AS first_at,max(last_seen) AS last_at
              FROM torrent_seen WHERE ` + p.sql() + ` GROUP BY torrent_id,source)
        WHERE last_at>=fromUnixTimestamp64Milli(?) AND last_at<=fromUnixTimestamp64Milli(?)
        GROUP BY source,bucket,updated ORDER BY bucket,source,updated LIMIT 50001` + querySettings
	args := append(p.args, q.StartTime.UnixMilli(), q.EndTime.UnixMilli())
	rows, err := c.conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []model.TorrentBucket{}
	for rows.Next() {
		if len(result) >= 50000 {
			return nil, model.ErrInvalid
		}
		var b model.TorrentBucket
		var updated uint8
		if err := rows.Scan(&b.Source, &b.Bucket, &updated, &b.Count); err != nil {
			return nil, err
		}
		b.Updated = updated != 0
		result = append(result, b)
	}
	return result, rows.Err()
}
