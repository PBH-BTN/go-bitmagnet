// Package model is the boundary between ingestion, storage and presentation.
package model

import (
	"errors"
	"time"
)

var ErrNotFound = errors.New("torrent not found")
var ErrBusy = errors.New("ingestion temporarily full")

type File struct {
	Path string `json:"path"`
	Size uint64 `json:"size"`
}

type Torrent struct {
	Scope     string    `json:"scope"`
	ID        string    `json:"id"`
	V1        string    `json:"v1"`
	V2        string    `json:"v2"`
	Name      string    `json:"name"`
	Category  string    `json:"category"`
	TotalSize uint64    `json:"total_size"`
	FileCount uint32    `json:"file_count"`
	Private   bool      `json:"private"`
	Files     []File    `json:"files"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Seeders   *uint32   `json:"seeders,omitempty"`
	Leechers  *uint32   `json:"leechers,omitempty"`
	Source    string    `json:"source"`
}
type Search struct {
	Scope, Query, Category, Sort string
	MinSize, MaxSize             uint64
	Limit, Offset                int
}
type Result struct {
	Items   []Torrent `json:"items"`
	HasMore bool      `json:"has_more"`
}
type Import struct {
	Scope, Hash, Name, Source string
	TotalSize                 uint64
	Torrent                   []byte
	Magnet                    string
	Private                   bool
}
type Stats struct {
	StartedAt      time.Time         `json:"started_at"`
	DatabaseOK     bool              `json:"database_ok"`
	CrawlerEnabled bool              `json:"crawler_enabled"`
	I2PEnabled     bool              `json:"i2p_enabled"`
	Discovered     uint64            `json:"discovered"`
	CacheHits      uint64            `json:"cache_hits"`
	Known          int               `json:"known"`
	Pending        int               `json:"pending"`
	Failed         uint64            `json:"failed"`
	Imported       uint64            `json:"imported"`
	Written        uint64            `json:"written"`
	Batches        uint64            `json:"batches"`
	Retries        uint64            `json:"retries"`
	WALBytes       int64             `json:"wal_bytes"`
	Buffered       int               `json:"buffered"`
	LastWrite      time.Time         `json:"last_write"`
	Routes         map[string]string `json:"routes"`
}
