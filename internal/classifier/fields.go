package classifier

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"magnetharvester/internal/model"
)

// The numeric values and field names follow BitMagnet's Torrent and
// Classification messages. Only these data fields are exposed to CEL.
var contentTypes = []string{"unknown", "movie", "tv_show", "music", "ebook", "comic", "audiobook", "game", "software", "xxx"}
var fileTypes = []string{"unknown", "archive", "audio", "data", "document", "image", "software", "subtitles", "video"}

func typeNumber(s string) int64 { return int64(max(0, slices.Index(contentTypes, s))) }

var extPattern = regexp.MustCompile(`(?i)[^/.]\.([a-z0-9]+)$`)

func extension(p string) string {
	m := extPattern.FindStringSubmatch(p)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}
func basePath(p, ext string) string {
	if ext == "" {
		return p
	}
	return p[:len(p)-len(ext)-1]
}

func (p *workflowProgram) fileType(ext string) int64 {
	for i := len(fileTypes) - 1; i > 0; i-- {
		if slices.Contains(p.source.Extensions[fileTypes[i]], ext) {
			return int64(i)
		}
	}
	switch formats["."+ext] {
	case "music", "audiobook":
		return 2
	case "comic", "ebook":
		return 4
	case "software", "game":
		return 6
	case "video":
		return 8
	}
	switch ext {
	case "7z", "zip", "rar", "tar", "gz", "bz2", "xz", "zst", "tgz":
		return 1
	case "dat", "csv", "db", "sql", "xml", "json":
		return 3
	case "doc", "docx", "txt", "odt", "xls", "xlsx", "ppt", "pptx", "md":
		return 4
	case "webp", "avif", "heic":
		return 5
	case "srt", "ssa", "ass", "sub", "vtt", "idx", "smi":
		return 7
	}
	return 0
}

type celFile struct {
	Index     int64  `cel:"index"`
	Path      string `cel:"path"`
	BasePath  string `cel:"basePath"`
	BaseName  string `cel:"baseName"`
	Size      int64  `cel:"size"`
	Extension string `cel:"extension"`
	FileType  int64  `cel:"fileType"`
}

type celTorrent struct {
	InfoHash           string    `cel:"infoHash"`
	Name               string    `cel:"name"`
	BaseName           string    `cel:"baseName"`
	Size               int64     `cel:"size"`
	Extension          string    `cel:"extension"`
	Files              []celFile `cel:"files"`
	FilesCount         int64     `cel:"filesCount"`
	FilesSize          int64     `cel:"filesSize"`
	FileExtensions     []string  `cel:"fileExtensions"`
	Seeders            int64     `cel:"seeders"`
	Leechers           int64     `cel:"leechers"`
	HasHint            bool      `cel:"hasHint"`
	HasHintedContentID bool      `cel:"hasHintedContentId"`
	Tags               []string  `cel:"tags"`
	Private            bool      `cel:"private"`
	Scope              string    `cel:"scope"`
	Source             string    `cel:"source"`
	Category           string    `cel:"category"`
}

type celResult struct {
	ContentType        int64    `cel:"contentType"`
	HasAttachedContent bool     `cel:"hasAttachedContent"`
	HasBaseTitle       bool     `cel:"hasBaseTitle"`
	Year               int64    `cel:"year"`
	Languages          []string `cel:"languages"`
	Episodes           []string `cel:"episodes"`
	VideoResolution    string   `cel:"videoResolution"`
	VideoSource        string   `cel:"videoSource"`
	VideoCodec         string   `cel:"videoCodec"`
	Video3D            string   `cel:"video3d"`
	ReleaseGroup       string   `cel:"releaseGroup"`
	ContentID          string   `cel:"contentId"`
	ContentSource      string   `cel:"contentSource"`
	Title              string   `cel:"title"`
	BaseTitle          string   `cel:"baseTitle"`
	Season             int64    `cel:"season"`
	Episode            int64    `cel:"episode"`
	Genres             []string `cel:"genres"`
	Tags               []string `cel:"tags"`
	Date               string   `cel:"date"`
	TMDBID             int64    `cel:"tmdbId"`
	IMDBID             string   `cel:"imdbId"`
}

func (p *workflowProgram) torrentFields(t model.Torrent) (*celTorrent, error) {
	ext := extension(t.Name)
	if t.FileCount > 1 || len(t.Files) > 1 {
		ext = ""
	}
	if t.TotalSize > math.MaxInt64 || len(t.Files) > 16384 {
		return nil, errors.New("torrent exceeds CEL input limits")
	}
	v := &celTorrent{
		InfoHash: cmp.Or(t.V1, t.V2, t.ID), Name: t.Name, BaseName: basePath(t.Name, ext), Size: int64(t.TotalSize),
		Extension: ext, FilesCount: int64(t.FileCount), HasHint: t.ContentType != "" && t.ContentType != "other" || hasID(t.Media),
		HasHintedContentID: hasID(t.Media), Tags: t.Tags, Private: t.Private, Scope: t.Scope, Source: t.Source, Category: t.Category,
	}
	if t.Hint != nil {
		v.HasHint = v.HasHint || t.Hint.HasValues()
		v.HasHintedContentID = v.HasHintedContentID || t.Hint.TMDBID != 0 || t.Hint.IMDBID != "" || len(t.Hint.ContentID) > 0 && string(t.Hint.ContentID) != "null"
	}
	if t.Seeders != nil {
		v.Seeders = int64(*t.Seeders)
	}
	if t.Leechers != nil {
		v.Leechers = int64(*t.Leechers)
	}
	files := t.Files
	if len(files) == 0 && (ext != "" || t.FileCount == 1) {
		files = []model.File{{Path: t.Name, Size: t.TotalSize}}
	}
	v.Files = make([]celFile, 0, len(files))
	v.FilesCount = max(v.FilesCount, int64(len(files)))
	pathBytes := 0
	for i, f := range files {
		pathBytes += len(f.Path)
		if pathBytes > 4<<20 || f.Size > uint64(math.MaxInt64-v.FilesSize) {
			return nil, errors.New("torrent files exceed CEL input limits")
		}
		ext := extension(f.Path)
		base := basePath(f.Path, ext)
		v.Files = append(v.Files, celFile{Index: int64(i), Path: f.Path, BasePath: base, BaseName: path.Base(base), Size: int64(f.Size), Extension: ext, FileType: p.fileType(ext)})
		v.FilesSize += int64(f.Size)
		if ext != "" {
			v.FileExtensions = append(v.FileExtensions, ext)
		}
	}
	if len(v.Files) == 0 {
		v.FilesSize = v.Size
	}
	slices.Sort(v.FileExtensions)
	v.FileExtensions = slices.Compact(v.FileExtensions)
	return v, nil
}

var threeD = regexp.MustCompile(`(?i)\b(?:3d|sbs|hsbs|hou|tab)\b`)

func (r *execution) resultFields() *celResult {
	m := r.Media
	v := &celResult{
		ContentType: typeNumber(m.ContentType), HasAttachedContent: r.attached, HasBaseTitle: m.Title != "",
		Year: int64(m.Year), Languages: m.Languages, VideoResolution: m.Resolution, VideoSource: m.VideoSource,
		VideoCodec: m.Codec, ReleaseGroup: m.ReleaseGroup, Title: m.Title, BaseTitle: m.Title, Season: int64(m.Season),
		Episode: int64(m.Episode), Tags: r.Tags, Genres: m.Genres, Date: r.date, TMDBID: int64(m.TMDBID), IMDBID: m.IMDBID,
	}
	if m.ContentType == "movie" || m.ContentType == "tv_show" {
		v.Video3D = strings.ToUpper(threeD.FindString(clean(r.t.Name)))
	}
	if r.t.Hint != nil && r.t.Hint.Video3D != "" {
		v.Video3D = r.t.Hint.Video3D
	}
	if m.Season > 0 || m.Episode > 0 {
		s := fmt.Sprintf("S%02d", m.Season)
		if m.Episode > 0 {
			s += fmt.Sprintf("E%02d", m.Episode)
		}
		v.Episodes = []string{s}
	}
	if m.TMDBID != 0 {
		v.ContentID = strconv.Itoa(m.TMDBID)
		v.ContentSource = "tmdb"
	} else if m.IMDBID != "" {
		v.ContentID = m.IMDBID
		v.ContentSource = "imdb"
	}
	return v
}
