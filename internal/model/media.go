package model

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"
)

type Media struct {
	Title        string   `json:"title"`
	ContentType  string   `json:"content_type"`
	Resolution   string   `json:"resolution"`
	Codec        string   `json:"codec"`
	VideoSource  string   `json:"video_source"`
	ReleaseGroup string   `json:"release_group"`
	IMDBID       string   `json:"imdb_id"`
	Overview     string   `json:"overview"`
	PosterPath   string   `json:"poster_path"`
	Year         int      `json:"year"`
	Season       int      `json:"season"`
	Episode      int      `json:"episode"`
	TMDBID       int      `json:"tmdb_id"`
	Languages    []string `json:"languages"`
	Genres       []string `json:"genres"`
}
type Bucket struct {
	Value string `json:"value"`
	Count uint64 `json:"count"`
}
type Change struct {
	Reprocess   ReprocessOptions `json:"reprocess,omitempty"`
	Scope       string           `json:"scope"`
	Action      string           `json:"action"`
	IDs         []string         `json:"ids"`
	Category    string           `json:"category"`
	ContentType string           `json:"content_type"`
	Tags        []string         `json:"tags"`
}

var ErrInvalid = errors.New("管理操作参数无效")
var ErrBlocked = errors.New("此哈希已被屏蔽")

func ValidContentType(v string) bool {
	return slices.Contains([]string{"movie", "tv_show", "music", "ebook", "comic", "audiobook", "game", "software", "xxx", "other"}, v)
}
func ValidCategory(v string) bool {
	return slices.Contains([]string{"video", "audio", "book", "software", "image", "other"}, v)
}
func (ch *Change) Validate() error {
	if ch.Scope == "" {
		ch.Scope = "public"
	}
	if ch.Scope != "public" && ch.Scope != "i2p" || len(ch.IDs) == 0 || len(ch.IDs) > 100 {
		return ErrInvalid
	}
	for i, id := range ch.IDs {
		if len(id) != 64 {
			return ErrInvalid
		}
		if _, err := hex.DecodeString(id); err != nil {
			return ErrInvalid
		}
		ch.IDs[i] = strings.ToLower(id)
	}
	slices.Sort(ch.IDs)
	ch.IDs = slices.Compact(ch.IDs)
	switch ch.Action {
	case "add_tags", "set_tags", "remove_tags":
		if len(ch.Tags) > 64 || len(ch.Tags) == 0 && ch.Action != "set_tags" {
			return ErrInvalid
		}
		for i, tag := range ch.Tags {
			tag = strings.TrimSpace(tag)
			if tag == "" || len(tag) > 96 || strings.ContainsAny(tag, ",\x00\n\r\t") {
				return ErrInvalid
			}
			ch.Tags[i] = tag
		}
	case "classify":
		if ch.Category == "" && ch.ContentType == "" || ch.Category != "" && !ValidCategory(ch.Category) || ch.ContentType != "" && !ValidContentType(ch.ContentType) {
			return ErrInvalid
		}
	case "reclassify", "hide", "block", "restore", "delete":
	default:
		return ErrInvalid
	}
	return nil
}
