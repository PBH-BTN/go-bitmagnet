// Package classifier extracts release metadata locally. Network lookups are
// optional and explicit, so classification never waits for an external service.
package classifier

import (
	"context"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

type Options struct {
	RulesFile, TMDBKey, Language string
	Client                       *http.Client
	CacheSize                    int
	CacheTTL, MinInterval        time.Duration
	Workflow                     string
	WorkflowFiles                []string
	Keywords, Extensions         map[string][]string
	Flags                        map[string]any
	DeleteXXX                    bool
	// Lookup must be local and respect the input scope.
	Lookup func(context.Context, string, model.Media, bool) (model.Media, bool, error)
}

// Engine is safe for concurrent use.
type Engine struct {
	rules   []rule
	tmdb    *tmdb
	program *workflowProgram
	lookup  func(context.Context, string, model.Media, bool) (model.Media, bool, error)
}

func New(opts Options) (*Engine, error) {
	program, err := compileWorkflows(opts)
	if err != nil {
		return nil, err
	}
	db, err := newTMDB(opts)
	if err != nil {
		return nil, err
	}
	return &Engine{rules: program.source.Rules, program: program, tmdb: db, lookup: opts.Lookup}, nil
}

// Subtypes that the coarse category from the full file tree can't distinguish.
var formats = func() map[string]string {
	m := map[string]string{}
	for kind, extensions := range map[string]string{
		"video":     "mkv mk3d mp4 m4v avi mov wmv webm ts m2ts mts vob ogm flv mpg mpeg 3gp rmvb divx asf",
		"music":     "mp3 aac m4a flac wav ogg oga opus ape alac wma aiff dff dsf wv",
		"comic":     "cbz cbr cb7 cbt cba",
		"ebook":     "epub pdf mobi azw azw3 fb2 lit djvu chm rtf",
		"audiobook": "m4b aa aax",
		"game":      "nsp xci nsz cia gba nds nes gcz wbfs",
		"software":  "exe msi apk apkx xapk deb rpm appimage iso dmg pkg ipa vhd vhdx img vmx ova",
	} {
		for _, ext := range strings.Fields(extensions) {
			m["."+ext] = kind
		}
	}
	return m
}()

func format(name string) string { return formats[strings.ToLower(path.Ext(name))] }

type evidence struct {
	kind, main     string
	multipleVideos bool
	adult          bool
}

func inspect(t model.Torrent) evidence {
	var out evidence
	// Prefer a more precise subtype when it accounts for the bulk of
	// recognized files. Keep the pre-truncation category for partial lists.
	type weight struct {
		bytes, largest uint64
		name           string
	}
	weights := make(map[string]weight)
	var videos int
	for _, f := range t.Files {
		kind := format(f.Path)
		if kind == "video" || kind == "" && t.Category == "image" {
			out.adult = out.adult || adultRE.MatchString(clean(f.Path))
		}
		if kind == "" {
			continue
		}
		if kind == "video" {
			videos++
		}
		w := weights[kind]
		w.bytes += f.Size
		if f.Size > w.largest || w.name == "" || f.Size == w.largest && f.Path < w.name {
			w.name, w.largest = f.Path, f.Size
		}
		weights[kind] = w
	}
	out.multipleVideos = videos > 1
	out.kind = format(t.Name)
	for kind, w := range weights {
		if winner, found := weights[out.kind]; !found || w.bytes > winner.bytes || w.bytes == winner.bytes && kind < out.kind {
			out.kind = kind
		}
	}
	if out.kind == "" || len(t.Files) < int(t.FileCount) && weights[out.kind].bytes <= t.TotalSize/2 {
		switch t.Category {
		case "video", "software":
			out.kind = t.Category
		case "book":
			if out.kind != "comic" {
				out.kind = "ebook"
			}
		case "audio":
			if out.kind != "audiobook" {
				out.kind = "music"
			}
		}
	}
	out.main = weights[out.kind].name
	return out
}

var (
	separators  = strings.NewReplacer(".", " ", "_", " ", "【", "[", "】", "]", "（", "(", "）", ")")
	adultRE     = regexp.MustCompile(`(?i)\b(?:xxx|porn(?:o|ography)?|hentai|nsfw|jav|adult\s*only|18\+only)\b|成人视频|成人影片|無修正|无码成人`)
	audiobookRE = regexp.MustCompile(`(?i)\b(?:audio[ -]?books?|audible|unabridged|audiolibro|hörbuch|аудиокнига)\b|有声(?:书|读物|小说)|有聲(?:書|小說)`)
	comicRE     = regexp.MustCompile(`(?i)\b(?:comics?|manga|manhwa|graphic novel)\b|漫画|漫畫`)
	gameRE      = regexp.MustCompile(`(?i)\b(?:games?|game of the year|fitgirl|dodi|gog|codex|skidrow|rune|plaza|tenoke|elamigos|reloaded|xbox(?:360)?|ps[1-5p]|nintendo[ -]?switch|nsw|steamrip|pc[ -]?game)\b|单机游戏|遊戲`)
	softwareRE  = regexp.MustCompile(`(?i)\b(?:x64|x86|amd64|arm64|win(?:32|64|dows)|macos|linux|android|portable|keygen|crack(?:ed)?)\b`)
	ebookRE     = regexp.MustCompile(`(?i)\b(?:ebooks?|epub|mobi|pdf)\b|电子书|電子書`)
	musicRE     = regexp.MustCompile(`(?i)\b(?:flac|mp3|discography|lossless|cd[ -]?rip|album|320[ ]?kbps)\b|无损音乐|無損音樂`)
	animeRE     = regexp.MustCompile(`(?i)\b(?:anime|animation|ova|ona|subsplease|erai[ -]?raws|horriblesubs|judas|anime[ -]?time)\b|动漫|動畫|动画|字幕组|字幕組|新番`)
)

func clean(name string) string { return separators.Replace(name) }

func contentType(name string, ev evidence, video, series bool) string {
	switch {
	case ev.adult || adultRE.MatchString(name):
		return "xxx"
	case ev.kind == "audiobook" || audiobookRE.MatchString(name):
		return "audiobook"
	case ev.kind == "comic" || ev.kind != "video" && comicRE.MatchString(name):
		return "comic"
	case ev.kind == "ebook":
		return "ebook"
	case ev.kind == "music":
		return "music"
	case ev.kind == "game" || ev.kind != "video" && gameRE.MatchString(name) && (ev.kind == "software" || !video):
		return "game"
	case ev.kind == "software":
		return "software"
	case series:
		return "tv_show"
	case video || ev.kind == "video":
		return "movie"
	case musicRE.MatchString(name):
		return "music"
	case ebookRE.MatchString(name):
		return "ebook"
	case softwareRE.MatchString(name):
		return "software"
	default:
		return "other"
	}
}

// Classify is the media-only compatibility API. Use Evaluate for workflows
// that can add tags, request enrichment, delete an item, or report errors.
func (e *Engine) Classify(t model.Torrent) model.Media {
	if e.program != nil {
		d, err := e.Evaluate(context.Background(), t)
		if err == nil {
			return d.Media
		}
	}
	return e.classifyLocal(t)
}

func (e *Engine) classifyLocal(t model.Torrent) model.Media {
	ev := inspect(t)
	m, series, anime := parseName(t.Name)
	if ev.kind == "video" && ev.main != "" && ev.main != t.Name {
		f, isSeries, isAnime := parseName(path.Base(strings.ReplaceAll(ev.main, `\`, "/")))
		if m.Resolution == "" {
			m.Resolution = f.Resolution
		}
		if m.Codec == "" {
			m.Codec = f.Codec
		}
		if m.VideoSource == "" {
			m.VideoSource = f.VideoSource
		}
		if m.ReleaseGroup == "" {
			m.ReleaseGroup = f.ReleaseGroup
		}
		if len(m.Languages) == 0 {
			m.Languages = f.Languages
		}
		if !ev.multipleVideos {
			if !series {
				m.Season, m.Episode = f.Season, f.Episode
			}
			if m.Year == 0 {
				m.Year = f.Year
			}
			if m.IMDBID == "" {
				m.IMDBID = f.IMDBID
			}
			if m.TMDBID == 0 {
				m.TMDBID = f.TMDBID
			}
		}
		series = series || isSeries
		anime = anime || isAnime
	}
	name := clean(t.Name)
	video := m.Resolution != "" || m.Codec != "" || m.VideoSource != "" || m.IMDBID != "" || m.TMDBID != 0 || anime || series
	m.ContentType = contentType(name, ev, video, series)
	if e.program != nil {
		m.ContentType = e.program.customized(t, m)
	}
	if anime && (m.ContentType == "movie" || m.ContentType == "tv_show") {
		m.Genres = []string{"Animation"}
	}
	for _, r := range e.rules {
		if r.apply(t, &m) {
			break
		}
	}
	return m
}
