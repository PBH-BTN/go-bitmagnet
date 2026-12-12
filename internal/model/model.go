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
	Media
	Unverified   bool      `json:"unverified,omitempty"`
	Hint         *Hint     `json:"hint,omitempty"`
	Sources      []string  `json:"sources"`
	HasFilesInfo bool      `json:"has_files_info"`
	BaseCategory string    `json:"-"`
	Revision     uint64    `json:"-"`
	EnrichedAt   uint64    `json:"-"`
	Tags         []string  `json:"tags"`
	Hidden       bool      `json:"hidden"`
	Blocked      bool      `json:"blocked"`
	Scope        string    `json:"scope"`
	ID           string    `json:"id"`
	V1           string    `json:"v1"`
	V2           string    `json:"v2"`
	Name         string    `json:"name"`
	Category     string    `json:"category"`
	TotalSize    uint64    `json:"total_size"`
	FileCount    uint32    `json:"file_count"`
	Private      bool      `json:"private"`
	Files        []File    `json:"files"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Seeders      *uint32   `json:"seeders,omitempty"`
	Leechers     *uint32   `json:"leechers,omitempty"`
	Source       string    `json:"source"`
}
type Filter struct {
	ContentType, Resolution, Category string
	Video3D                           bool
}

type Search struct {
	Scope, Query, Sort, Visibility string
	Limit, Offset                  int
	Hashes                         []string
	MinSize, MaxSize               uint64
	MinSeeders                     int

	Category, ContentType, Source, Tag                      string
	Language, Genre, Resolution, Codec, IMDBID, VideoSource string
	Year, Season, Episode, TMDBID                           int
	Years                                                   []int
	GenreAll, SourceAll, TagAll                             bool
	AnyOf                                                   []Filter

	Files, Facets, PublicOnly, IncludeFiles bool
	AfterID                                 string
	EnrichBefore                            uint64
	Unclassified                            bool
	CreatedBefore                           time.Time
	ContentTypes                            []string
}
type Result struct {
	Total   uint64              `json:"total"`
	Facets  map[string][]Bucket `json:"facets,omitempty"`
	Items   []Torrent           `json:"items"`
	HasMore bool                `json:"has_more"`
}
type Import struct {
	Index                     bool
	HashV2                    string
	Hint                      *Hint
	Scope, Hash, Name, Source string
	TotalSize                 uint64
	Torrent                   []byte
	Magnet                    string
	Private                   bool
}
type Stats struct {
	ProcessorEnabled bool              `json:"processor_enabled"`
	Mode             string            `json:"mode"`
	StartedAt        time.Time         `json:"started_at"`
	DatabaseOK       bool              `json:"database_ok"`
	CrawlerEnabled   bool              `json:"crawler_enabled"`
	I2PEnabled       bool              `json:"i2p_enabled"`
	Discovered       uint64            `json:"discovered"`
	CacheHits        uint64            `json:"cache_hits"`
	Known            int               `json:"known"`
	Pending          int               `json:"pending"`
	Failed           uint64            `json:"failed"`
	Imported         uint64            `json:"imported"`
	Written          uint64            `json:"written"`
	Batches          uint64            `json:"batches"`
	Retries          uint64            `json:"retries"`
	WALBytes         int64             `json:"wal_bytes"`
	Buffered         int               `json:"buffered"`
	LastWrite        time.Time         `json:"last_write"`
	Routes           map[string]string `json:"routes"`
}
