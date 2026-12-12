package model

import "encoding/json"

// Hint carries optional bitmagnet attributes separately from verified records.
// Some upstream fields have several encodings across export versions.
type Hint struct {
	ImportID        string          `json:"importId,omitempty"`
	ContentType     string          `json:"contentType,omitempty"`
	ContentSource   string          `json:"contentSource,omitempty"`
	ContentID       json.RawMessage `json:"contentId,omitempty"`
	Title           string          `json:"title,omitempty"`
	ReleaseDate     string          `json:"releaseDate,omitempty"`
	ReleaseYear     json.RawMessage `json:"releaseYear,omitempty"`
	Episodes        json.RawMessage `json:"episodes,omitempty"`
	VideoResolution string          `json:"videoResolution,omitempty"`
	VideoSource     string          `json:"videoSource,omitempty"`
	VideoCodec      string          `json:"videoCodec,omitempty"`
	Video3D         string          `json:"video3d,omitempty"`
	VideoModifier   string          `json:"videoModifier,omitempty"`
	ReleaseGroup    string          `json:"releaseGroup,omitempty"`
	PublishedAt     string          `json:"publishedAt,omitempty"`
	Season          int             `json:"season,omitempty"`
	Episode         int             `json:"episode,omitempty"`
	TMDBID          int             `json:"tmdbId,omitempty"`
	IMDBID          string          `json:"imdbId,omitempty"`
	Languages       []string        `json:"languages,omitempty"`
	Genres          []string        `json:"genres,omitempty"`
	Tags            []string        `json:"tags,omitempty"`
}

func (h Hint) HasValues() bool {
	return h.ImportID != "" || h.ContentType != "" || h.ContentSource != "" || h.ContentID != nil || h.Title != "" || h.ReleaseDate != "" || h.ReleaseYear != nil || h.Episodes != nil || h.VideoResolution != "" || h.VideoSource != "" || h.VideoCodec != "" || h.Video3D != "" || h.VideoModifier != "" || h.ReleaseGroup != "" || h.PublishedAt != "" || h.Season != 0 || h.Episode != 0 || h.TMDBID != 0 || h.IMDBID != "" || len(h.Languages)+len(h.Genres)+len(h.Tags) > 0
}
