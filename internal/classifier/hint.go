package classifier

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"magnetharvester/internal/model"
)

// ApplyHint overlays supplied attributes atomically, preserving inferred fields.
func ApplyHint(t *model.Torrent) error {
	if t.Hint == nil {
		return nil
	}
	h := t.Hint
	m := t.Media
	first := t.FirstSeen
	for _, v := range []string{h.ImportID, h.Title, h.ContentSource, h.VideoResolution, h.VideoSource, h.VideoCodec, h.Video3D, h.VideoModifier, h.ReleaseGroup} {
		if len(v) > 4096 || strings.ContainsAny(v, "\n\r\x00") || !utf8.ValidString(v) {
			return errors.New("invalid import attribute")
		}
	}
	if h.ContentType != "" {
		k := strings.ToLower(strings.TrimSpace(h.ContentType))
		switch k {
		case "tv", "tvshow", "tv-show", "series":
			k = "tv_show"
		case "unknown":
			k = "other"
		}
		if !model.ValidContentType(k) {
			return errors.New("invalid contentType")
		}
		m.ContentType = k
	}
	m.Title = cmp.Or(strings.TrimSpace(h.Title), m.Title)
	m.ReleaseGroup = cmp.Or(strings.TrimSpace(h.ReleaseGroup), m.ReleaseGroup)
	for key, v := range map[string]string{"codec": h.VideoCodec, "resolution": h.VideoResolution, "source": h.VideoSource} {
		if v == "" {
			continue
		}
		if len(v) > 64 {
			return errors.New("invalid video attribute")
		}
		a, _, _ := parseName("Hint " + v)
		switch key {
		case "codec":
			m.Codec = cmp.Or(a.Codec, v)
		case "resolution":
			m.Resolution = cmp.Or(a.Resolution, v)
		case "source":
			m.VideoSource = cmp.Or(a.VideoSource, v)
		}
	}
	id, err := hintValue(h.ContentID)
	if err != nil {
		return err
	}
	tmdb, imdb := h.TMDBID, strings.ToLower(h.IMDBID)
	source := strings.ToLower(h.ContentSource)
	if id != "" {
		if source == "" {
			if strings.HasPrefix(strings.ToLower(id), "tt") {
				source = "imdb"
			} else {
				source = "tmdb"
			}
		}
		switch source {
		case "imdb":
			id = strings.ToLower(id)
			if imdb != "" && id != imdb {
				return errors.New("conflicting IMDb IDs")
			}
			imdb = id
		case "tmdb":
			n, err := strconv.Atoi(id)
			if err != nil || n <= 0 || tmdb != 0 && tmdb != n {
				return errors.New("invalid TMDB ID")
			}
			tmdb = n
		default:
			return errors.New("invalid contentSource")
		}
	}
	if tmdb < 0 || tmdb > 2147483647 || imdb != "" && !imdbID.MatchString(imdb) {
		return errors.New("invalid content ID")
	}
	m.TMDBID = cmp.Or(tmdb, m.TMDBID)
	m.IMDBID = cmp.Or(imdb, m.IMDBID)
	if h.ReleaseDate != "" {
		d, err := time.Parse("2006-01-02", h.ReleaseDate)
		if err != nil {
			d, err = time.Parse(time.RFC3339, h.ReleaseDate)
		}
		if err != nil {
			return fmt.Errorf("releaseDate: %w", err)
		}
		m.Year = d.Year()
	}
	y, err := hintValue(h.ReleaseYear)
	if err != nil {
		return err
	}
	if y != "" {
		m.Year, err = strconv.Atoi(y)
		if err != nil || m.Year == 0 {
			return errors.New("invalid releaseYear")
		}
	}
	if m.Year != 0 && (m.Year < 1800 || m.Year > 2099) {
		return errors.New("invalid releaseYear")
	}
	if h.PublishedAt != "" {
		first, err = time.Parse(time.RFC3339, h.PublishedAt)
		if err != nil {
			first, err = time.Parse("2006-01-02", h.PublishedAt)
		}
		if err != nil {
			return fmt.Errorf("publishedAt: %w", err)
		}
		first = first.UTC()
	}
	if len(h.Episodes) > 0 && string(h.Episodes) != "null" {
		if len(h.Episodes) > 65536 {
			return errors.New("episodes too large")
		}
		var raw any
		if err := json.Unmarshal(h.Episodes, &raw); err != nil {
			return err
		}
		s, e, ok := hintEpisodes(raw)
		if !ok {
			return errors.New("invalid episodes")
		}
		m.Season, m.Episode = cmp.Or(s, m.Season), cmp.Or(e, m.Episode)
	}
	m.Season, m.Episode = cmp.Or(h.Season, m.Season), cmp.Or(h.Episode, m.Episode)
	if m.Season < 0 || m.Episode < 0 || m.Season > 9999 || m.Episode > 99999 {
		return errors.New("invalid season or episode")
	}
	if len(h.Languages) > 0 {
		m.Languages = nil
		if len(h.Languages) > 64 {
			return errors.New("too many languages")
		}
		for _, lang := range h.Languages {
			lang = strings.ToLower(strings.TrimSpace(lang))
			lang, _, _ = strings.Cut(strings.ReplaceAll(lang, "_", "-"), "-")
			lang = cmp.Or(languages[lang], lang)
			if !langCode.MatchString(lang) {
				return errors.New("invalid language")
			}
			if !slices.Contains(m.Languages, lang) {
				m.Languages = append(m.Languages, lang)
			}
		}
	}
	if len(h.Genres) > 0 {
		if len(h.Genres) > 64 {
			return errors.New("too many genres")
		}
		m.Genres = nil
		for _, g := range h.Genres {
			g = strings.TrimSpace(g)
			if g == "" || len(g) > 96 || strings.ContainsAny(g, "\x00\n\r") {
				return errors.New("invalid genre")
			}
			if !slices.Contains(m.Genres, g) {
				m.Genres = append(m.Genres, g)
			}
		}
	}
	tags := t.Tags
	if len(h.Tags) > 0 {
		a, err := tagAction("add_tag", h.Tags)
		if err != nil {
			return err
		}
		r := execution{Decision: Decision{Tags: tags}}
		if err := a(&r); err != nil {
			return err
		}
		tags = r.Tags
	}
	t.Media, t.Tags, t.FirstSeen = m, tags, first
	return nil
}

func hintValue(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if len(raw) > 128 {
		return "", errors.New("attribute too long")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s), nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return "", errors.New("expected integer or string attribute")
	}
	return strconv.Itoa(n), nil
}

func hintEpisodes(v any) (int, int, bool) {
	switch x := v.(type) {
	case string:
		m, series, _ := parseName("Hint " + x)
		return m.Season, m.Episode, series
	case float64:
		return 0, int(x), float64(int(x)) == x && x >= 0
	case []any:
		if len(x) == 0 {
			return 0, 0, true
		}
		return hintEpisodes(x[0])
	case map[string]any:
		if len(x) == 0 {
			return 0, 0, true
		}
		if x["season"] != nil || x["episode"] != nil {
			s, e := 0, 0
			for k, num := range x {
				n, ok := num.(float64)
				if !ok || float64(int(n)) != n {
					return 0, 0, false
				}
				if k == "season" {
					s = int(n)
				} else if k == "episode" {
					e = int(n)
				}
			}
			return s, e, true
		}
		s, ep := 10000, 100000
		for k, values := range x {
			n, err := strconv.Atoi(k)
			if err != nil || n < 0 || n > 9999 {
				return 0, 0, false
			}
			if n >= s {
				continue
			}
			s, ep = n, 100000
			switch entries := values.(type) {
			case map[string]any:
				for k := range entries {
					e, err := strconv.Atoi(k)
					if err != nil || e < 0 || e > 99999 {
						return 0, 0, false
					}
					ep = min(ep, e)
				}
			case []any:
				for _, entry := range entries {
					_, e, ok := hintEpisodes(entry)
					if !ok {
						return 0, 0, false
					}
					ep = min(ep, e)
				}
			case nil:
			default:
				return 0, 0, false
			}
		}
		if ep == 100000 {
			ep = 0
		}
		return s, ep, true
	}
	return 0, 0, false
}
