// Package clickhouse intentionally has no dependency on the crawler's transports.
package clickhouse

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"magnetharvester/internal/model"
)

//go:embed schema.sql
var schema string

type Config struct {
	Basic         bool   `yaml:"-"`
	Address       string `yaml:"address"`
	Database      string `yaml:"database"`
	Username      string `yaml:"username"`
	Password      string `yaml:"password"`
	TLS           bool   `yaml:"tls"`
	Compression   string `yaml:"compression"`
	MaxOpen       int    `yaml:"max_open_connections"`
	MaxIdle       int    `yaml:"max_idle_connections"`
	DialTimeoutMS int    `yaml:"dial_timeout_ms"`
}

func DefaultConfig() Config {
	return Config{Address: "127.0.0.1:9000", Database: "magnet", Username: "default", Compression: "lz4", MaxOpen: 8, MaxIdle: 4, DialTimeoutMS: 5000}
}

var dbName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]*$")

func (c Config) Validate() error {
	if !dbName.MatchString(c.Database) || c.Username == "" || c.MaxOpen < 1 || c.MaxIdle < 0 || c.MaxIdle > c.MaxOpen || c.DialTimeoutMS <= 0 {
		return errors.New("invalid clickhouse database, user, pool limits or timeout")
	}
	if c.Compression != "lz4" && c.Compression != "zstd" && c.Compression != "none" {
		return errors.New("clickhouse.compression must be lz4, zstd or none")
	}
	host, port, err := net.SplitHostPort(c.Address)
	if err != nil || host == "" || port == "" {
		return errors.New("clickhouse.address must be host:port")
	}
	return nil
}

type Client struct {
	conn  driver.Conn
	basic bool
}

func Open(c Config) (*Client, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	// Native uses its own net.Dialer (also with TLS). Never take HTTP transports,
	// proxy settings, or an application DialContext here.
	opts := &ch.Options{Protocol: ch.Native, Addr: []string{c.Address}, Auth: ch.Auth{Database: c.Database, Username: c.Username, Password: c.Password}, MaxOpenConns: c.MaxOpen, MaxIdleConns: c.MaxIdle, DialTimeout: time.Duration(c.DialTimeoutMS) * time.Millisecond}
	if c.TLS {
		host, _, _ := net.SplitHostPort(c.Address)
		opts.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	switch c.Compression {
	case "lz4":
		opts.Compression = &ch.Compression{Method: ch.CompressionLZ4}
	case "zstd":
		opts.Compression = &ch.Compression{Method: ch.CompressionZSTD}
	}
	conn, err := ch.Open(opts)
	if err != nil {
		return nil, err
	}
	return &Client{conn, c.Basic}, nil
}
func (c *Client) Close() error                   { return c.conn.Close() }
func (c *Client) Ping(ctx context.Context) error { return c.conn.Ping(ctx) }
func Migrate(ctx context.Context, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	target, err := Open(cfg)
	if err != nil {
		return err
	}
	defer target.Close()
	if err = target.Ping(ctx); err != nil {
		var ex *ch.Exception
		if !errors.As(err, &ex) || ex.Code != 81 {
			return err
		}
		base := cfg
		base.Database = "default"
		db, e := Open(base)
		if e != nil {
			return e
		}
		defer db.Close()
		if e = db.conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+cfg.Database); e != nil {
			return e
		}
	}
	ddl := schema
	if cfg.Basic {
		ddl = basicSchema
	}
	for _, q := range strings.Split(ddl, ";") {
		if strings.TrimSpace(q) != "" {
			if err = target.conn.Exec(ctx, q); err != nil {
				return fmt.Errorf("schema migration: %w", err)
			}
		}
	}
	return nil
}
func (c *Client) RepairAliases(ctx context.Context) error {
	if c.basic {
		return errors.New("repair-aliases requires full mode")
	}
	return c.conn.Exec(ctx, "INSERT INTO torrent_alias_v1 SELECT scope, toFixedString(v1,20), torrent_id FROM torrent_meta FINAL WHERE length(v1)=20")
}

var statements = map[string]string{
	"meta":   "INSERT INTO torrent_meta (scope,torrent_id,v1,has_v2,name,category,total_size,file_count,is_private,paths,sizes,media,initial_tags,initial_enriched_at)",
	"edit":   "INSERT INTO torrent_edits (scope,torrent_id,v1,has_v2,revision,tags,hidden,blocked,edited_category,edited_media,enriched_at)",
	"seen":   "INSERT INTO torrent_seen (scope,torrent_id,source,first_seen,last_seen)",
	"health": "INSERT INTO torrent_health (scope,torrent_id,source,observed,seeders,leechers)",
	"hint":   "INSERT INTO torrent_hints (scope,hash,source,name,total_size,is_private,observed,import_id,attributes)",
}

func bit(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func (c *Client) Insert(ctx context.Context, kind string, items []model.Torrent) error {
	if len(items) == 0 {
		return nil
	}
	q, ok := statements[kind]
	if kind == "import" && !c.basic {
		q, ok = strings.Replace(statements["meta"], "torrent_meta", "torrent_imported", 1), true
	}
	if c.basic {
		if kind != "meta" {
			return errors.New("basic mode only accepts basic rows")
		}
		q = "INSERT INTO torrent_basic (scope,v1,v2,name,total_size)"
	}
	if !ok {
		return errors.New("unknown write stream")
	}
	batch, err := c.conn.PrepareBatch(ctx, q)
	if err != nil {
		return err
	}
	defer func() {
		if !batch.IsSent() {
			_ = batch.Abort()
		}
	}()
	for _, t := range items {
		if c.basic {
			v1, e := hex.DecodeString(t.V1)
			v2, err := hex.DecodeString(t.V2)
			if e != nil || err != nil || t.Private {
				return errors.New("invalid basic row")
			}
			if e = batch.Append(t.Scope, string(v1), string(v2), t.Name, t.TotalSize); e != nil {
				return e
			}
			continue
		}
		id, e := hex.DecodeString(t.ID)
		if e != nil {
			return e
		}
		switch kind {
		case "meta", "import":
			v1, e := hex.DecodeString(t.V1)
			if e != nil {
				return e
			}
			paths := make([]string, len(t.Files))
			sizes := make([]uint64, len(t.Files))
			for i, f := range t.Files {
				paths[i] = f.Path
				sizes[i] = f.Size
			}
			err = batch.Append(t.Scope, string(id), string(v1), bit(t.V2 != ""), t.Name, t.Category, t.TotalSize, t.FileCount, bit(t.Private), paths, sizes, mediaTuple(t.Media), t.Tags, t.EnrichedAt)
		case "edit":
			v1, e := hex.DecodeString(t.V1)
			if e != nil {
				return e
			}
			err = batch.Append(t.Scope, string(id), string(v1), bit(t.V2 != ""), t.Revision, t.Tags, bit(t.Hidden), bit(t.Blocked), t.Category, mediaTuple(t.Media), t.EnrichedAt)
		case "seen":
			err = batch.Append(t.Scope, string(id), t.Source, t.FirstSeen, t.LastSeen)
		case "health":
			err = batch.Append(t.Scope, string(id), t.Source, t.LastSeen, *t.Seeders, *t.Leechers)
		case "hint":
			var importID, attributes string
			if t.Hint != nil {
				importID = t.Hint.ImportID
				b, e := json.Marshal(t.Hint)
				if e != nil {
					return e
				}
				attributes = string(b)
			}
			err = batch.Append(t.Scope, t.ID, t.Source, t.Name, t.TotalSize, bit(t.Private), t.LastSeen, importID, attributes)
		}
		if err != nil {
			return fmt.Errorf("encode %s: %w", kind, err)
		}
	}
	return batch.Send()
}

func mediaTuple(m model.Media) []any {
	return []any{m.Title, m.ContentType, m.Resolution, m.Codec, m.VideoSource, m.ReleaseGroup, m.IMDBID, m.Overview, m.PosterPath, uint32(m.Year), uint32(m.Season), uint32(m.Episode), uint32(m.TMDBID), m.Languages, m.Genres}
}

func (c *Client) Blocked(ctx context.Context) ([]model.Torrent, error) {
	if c.basic {
		return nil, nil
	}
	rows, err := c.conn.Query(ctx, "SELECT scope,lower(hex(torrent_id)),lower(hex(v1)),has_v2 FROM torrent_edits FINAL WHERE blocked=1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []model.Torrent
	for rows.Next() {
		var t model.Torrent
		var v2 uint8
		if err := rows.Scan(&t.Scope, &t.ID, &t.V1, &v2); err != nil {
			return nil, err
		}
		if v2 != 0 {
			t.V2 = t.ID
		}
		all = append(all, t)
	}
	return all, rows.Err()
}
