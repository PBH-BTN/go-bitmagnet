package httpapi

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

func magnet(t model.Torrent) string {
	if t.Private || t.Hidden || t.Blocked || t.Scope != "public" {
		return ""
	}
	var params []string
	if len(t.V1) == 40 && validHash(t.V1) {
		params = append(params, "xt=urn:btih:"+t.V1)
	}
	if len(t.V2) == 64 && validHash(t.V2) {
		params = append(params, "xt=urn:btmh:1220"+t.V2)
	}
	if len(params) == 0 {
		return ""
	}
	return "magnet:?" + strings.Join(params, "&") + "&dn=" + url.QueryEscape(t.Name)
}

func xmlError(w http.ResponseWriter, code int, desc string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = fmt.Fprint(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(struct {
		XMLName     xml.Name `xml:"error"`
		Code        int      `xml:"code,attr"`
		Description string   `xml:"description,attr"`
	}{Code: code, Description: desc})
}

type attribute struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type enclosure struct {
	URL    string `xml:"url,attr"`
	Length uint64 `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type feedItem struct {
	XMLName    xml.Name    `xml:"item"`
	Title      string      `xml:"title"`
	GUID       rssGUID     `xml:"guid"`
	Link       string      `xml:"link"`
	Size       uint64      `xml:"size"`
	PubDate    string      `xml:"pubDate,omitempty"`
	Category   string      `xml:"category,omitempty"`
	Attachment enclosure   `xml:"enclosure"`
	Attrs      []attribute `xml:"torznab:attr"`
}

type rssGUID struct {
	Value       string `xml:",chardata"`
	IsPermaLink bool   `xml:"isPermaLink,attr"`
}

// Keep caps, query predicates and item attributes in sync. A resolution is
// scoped to one content type, e.g. Movies/SD + TV/UHD isn't Movies/UHD.
type torznabCategory struct {
	id, name, types, resolutions, category string
	children                               []torznabCategory
}

const (
	sdRes  = "360p,480p,540p,576p,360i,480i,540i,576i"
	hdRes  = "720p,1080p,1440p,720i,1080i,1440i"
	uhdRes = "2160p,4320p,2160i,4320i"
)

var categories = []torznabCategory{
	{"2000", "Movies", "movie", "", "", []torznabCategory{
		{"2030", "Movies/SD", "movie", sdRes, "", nil},
		{"2040", "Movies/HD", "movie", hdRes, "", nil},
		{"2045", "Movies/UHD", "movie", uhdRes, "", nil},
		{"2060", "Movies/3D", "movie", "", "", nil},
	}},
	{"3000", "Audio", "music,audiobook", "", "", []torznabCategory{
		{"3030", "Audio/Audiobook", "audiobook", "", "", nil},
	}},
	{"4000", "PC", "software,game", "", "", []torznabCategory{
		{"4050", "PC/Games", "game", "", "", nil},
	}},
	{"5000", "TV", "tv_show", "", "", []torznabCategory{
		{"5030", "TV/SD", "tv_show", sdRes, "", nil},
		{"5040", "TV/HD", "tv_show", hdRes, "", nil},
		{"5045", "TV/UHD", "tv_show", uhdRes, "", nil},
	}},
	{"6000", "XXX", "xxx", "", "", []torznabCategory{
		{"6070", "XXX/Other", "xxx", "", "", nil},
	}},
	{"7000", "Books", "ebook,comic,audiobook", "", "", []torznabCategory{
		{"7020", "Books/EBook", "ebook", "", "", nil},
		{"7030", "Books/Comics", "comic", "", "", nil},
	}},
	{"8000", "Other", "other", "", "", nil},
	{"100001", "Images", "", "", "image", nil},
}

// The same token boundaries are used by the ClickHouse category predicate.
var video3DToken = regexp.MustCompile(`(?i)\b3d(?:sbs|ou)?\b`)

func video3D(name string) string {
	match := video3DToken.FindString(strings.ReplaceAll(name, "_", " "))
	if match == "" {
		return ""
	}
	return "V" + strings.ToUpper(match)
}

func torznabCaps(w http.ResponseWriter) {
	_, _ = fmt.Fprint(w, xml.Header, `<caps><server title="MagnetHarvester"/><limits max="100" default="25"/><searching>
<search available="yes" supportedParams="q,cat"/>
<movie-search available="yes" supportedParams="q,cat,imdbid,tmdbid,year"/>
<tv-search available="yes" supportedParams="q,cat,imdbid,tmdbid,season,ep"/>
<music-search available="yes" supportedParams="q,cat,artist,album"/>
<audio-search available="yes" supportedParams="q,cat,artist,album"/>
<book-search available="yes" supportedParams="q,cat,author,title"/>
</searching><categories>`)
	for _, c := range categories {
		_, _ = fmt.Fprintf(w, `<category id="%s" name="%s">`, c.id, c.name)
		for _, sub := range c.children {
			_, _ = fmt.Fprintf(w, `<subcat id="%s" name="%s"/>`, sub.id, sub.name)
		}
		_, _ = fmt.Fprint(w, "</category>")
	}
	_, _ = fmt.Fprint(w, "</categories></caps>")
}

func torznabFilter(p *model.Search, ids []string) error {
	if len(ids) == 0 || len(ids) == 1 && ids[0] == "" {
		return nil
	}
	requested := map[string]bool{}
	for _, list := range ids {
		for code := range strings.SplitSeq(list, ",") {
			if len(requested) > 128 {
				return errors.New("too many categories")
			}
			code = strings.TrimSpace(code)
			if _, err := strconv.ParseUint(code, 10, 32); err != nil {
				return errors.New("invalid category")
			}
			requested[code] = true
		}
	}
	add := func(c torznabCategory) {
		p.AnyOf = append(p.AnyOf, model.Filter{ContentType: c.types, Resolution: c.resolutions, Category: c.category, Video3D: c.id == "2060"})
	}
	for _, c := range categories {
		if requested[c.id] {
			add(c)
			continue
		}
		for _, sub := range c.children {
			if requested[sub.id] {
				add(sub)
			}
		}
	}
	// Clients often include unsupported subcategories alongside known ones.
	if len(p.AnyOf) == 0 {
		return errors.New("unsupported category")
	}
	return nil
}

func torznabSearch(q url.Values, contentType string) (model.Search, error) {
	args := url.Values{}
	for _, name := range []string{"scope", "q", "offset", "limit", "min_size", "max_size", "sort"} {
		args.Set(name, q.Get(name))
	}
	if strings.TrimSpace(args.Get("q")) == "" {
		switch contentType {
		case "music":
			args.Set("q", q.Get("artist")+" "+q.Get("album"))
		case "ebook,comic,audiobook":
			args.Set("q", q.Get("author")+" "+q.Get("title"))
		}
	}
	if n, err := strconv.ParseUint(args.Get("limit"), 10, 32); err == nil && n > 100 {
		args.Set("limit", "100")
	}
	p, err := searchArgs(args)
	if err != nil || p.Scope != "public" {
		return p, errors.New("invalid parameters")
	}
	p.PublicOnly = true
	p.ContentType = contentType
	if p.Query == "" && q.Get("imdbid") == "" && q.Get("tmdbid") == "" && (q.Get("tvdbid") != "" || q.Get("tvmazeid") != "" || q.Get("rid") != "") {
		return p, errors.New("unsupported external identifier")
	}
	if err = torznabFilter(&p, q["cat"]); err != nil {
		return p, err
	}
	if v := q.Get("imdbid"); v != "" {
		digits := strings.TrimPrefix(strings.ToLower(v), "tt")
		n, err := strconv.ParseUint(digits, 10, 64)
		if err != nil || n == 0 || len(digits) > 12 {
			return p, errors.New("invalid imdbid")
		}
		p.IMDBID = "tt" + digits
	}
	for name, dest := range map[string]*int{"season": &p.Season, "ep": &p.Episode, "episode": &p.Episode, "year": &p.Year, "tmdbid": &p.TMDBID} {
		if raw := q.Get(name); raw != "" {
			n, err := strconv.ParseUint(raw, 10, 31)
			if err != nil || n == 0 || (*dest != 0 && *dest != int(n)) || (name != "tmdbid" && n > 65535) {
				return p, errors.New("invalid numeric parameter")
			}
			*dest = int(n)
		}
	}
	return p, nil
}

func torznabItem(t model.Torrent, uri string) feedItem {
	guid := "urn:btih:" + t.V1
	if t.V1 == "" {
		guid = "urn:btmh:1220" + t.V2
	}
	row := feedItem{Title: t.Name, GUID: rssGUID{Value: guid}, Link: uri, Size: t.TotalSize,
		Attachment: enclosure{uri, t.TotalSize, "application/x-bittorrent;x-scheme-handler/magnet"}}
	add := func(k string, v any) {
		if s := fmt.Sprint(v); s != "" {
			row.Attrs = append(row.Attrs, attribute{k, s})
		}
	}
	add("magneturl", uri)
	add("size", t.TotalSize)
	if !t.FirstSeen.IsZero() {
		row.PubDate = t.FirstSeen.UTC().Format(time.RFC1123Z)
		add("publishdate", row.PubDate)
	}
	contentType := t.ContentType
	if contentType == "" {
		contentType = map[string]string{"video": "movie", "audio": "music", "software": "software", "book": "ebook"}[t.Category]
	}
	if contentType == "" && t.Category != "" {
		contentType = "other"
	}
	for _, c := range categories {
		match := slices.Contains(strings.Split(c.types, ","), contentType)
		if c.types == "" {
			match = t.Category == c.category
		}
		if !match {
			continue
		}
		row.Category = c.name
		add("category", c.id)
		for _, sub := range c.children {
			if sub.id == "2060" && video3D(t.Name) == "" {
				continue
			}
			if sub.types == contentType && (sub.resolutions == "" || slices.Contains(strings.Split(sub.resolutions, ","), t.Resolution)) {
				row.Category = sub.name
				add("category", sub.id)
			}
		}
	}
	add("infohash", t.V1)
	add("infohashv2", t.V2)
	if t.Seeders != nil {
		add("seeders", *t.Seeders)
	}
	if t.Leechers != nil {
		add("leechers", *t.Leechers)
	}
	if t.Seeders != nil && t.Leechers != nil {
		add("peers", uint64(*t.Seeders)+uint64(*t.Leechers))
	}
	if t.FileCount > 0 {
		add("files", t.FileCount)
	}
	if t.Year > 0 {
		add("year", t.Year)
	}
	if t.Season > 0 {
		add("season", t.Season)
	}
	if t.Episode > 0 {
		add("episode", t.Episode)
	}
	if t.TMDBID > 0 {
		add("tmdb", t.TMDBID)
		add("tmdbid", t.TMDBID)
	}
	imdb := strings.TrimPrefix(t.IMDBID, "tt")
	add("imdb", imdb)
	add("imdbid", imdb)
	add("team", t.ReleaseGroup)
	add("video", t.Codec)
	add("resolution", t.Resolution)
	return row
}

func (a api) torznab(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	if len(r.URL.RawQuery) > 32<<10 {
		xmlError(w, 201, "Invalid parameters")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		xmlError(w, 201, "Invalid parameters")
		return
	}
	var kind string
	for _, key := range []string{"t", "scope", "q", "imdbid", "tmdbid", "year", "season", "ep", "episode", "limit", "offset"} {
		if len(q[key]) > 1 {
			xmlError(w, 201, "Invalid parameters")
			return
		}
	}
	switch q.Get("t") {
	case "caps":
		if a.backend.Stats().Mode == "basic" {
			_, _ = fmt.Fprint(w, xml.Header, `<caps><server title="MagnetHarvester"/><limits max="100" default="25"/><searching><search available="yes" supportedParams="q"/></searching><categories/></caps>`)
			return
		}
		torznabCaps(w)
		return
	case "", "search":
	case "movie":
		kind = "movie"
	case "tvsearch":
		kind = "tv_show"
	case "audio", "music":
		kind = "music"
	case "book":
		kind = "ebook,comic,audiobook"
	default:
		xmlError(w, 202, "Unsupported function")
		return
	}
	p, err := torznabSearch(q, kind)
	if err != nil || a.backend.Stats().Mode == "basic" && (kind != "" || len(p.AnyOf) != 0 || p.IMDBID != "" || p.TMDBID != 0 || p.Season != 0 || p.Episode != 0 || p.Year != 0) {
		xmlError(w, 201, "Invalid parameters")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := a.backend.Search(ctx, p)
	if err != nil {
		xmlError(w, 900, "Index unavailable")
		return
	}
	var items []feedItem
	for _, t := range res.Items {
		if uri := magnet(t); uri != "" {
			items = append(items, torznabItem(t, uri))
		}
	}
	// A lower bound allows clients to page without a second COUNT query.
	total := p.Offset + len(items)
	if res.HasMore {
		total++
	}
	_, _ = fmt.Fprint(w, xml.Header, `<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>MagnetHarvester</title><link>/torznab/api</link><description>Public torrent index</description>`)
	_, _ = fmt.Fprintf(w, `<torznab:response offset="%d" total="%d"/>`, p.Offset, total)
	e := xml.NewEncoder(w)
	for _, item := range items {
		if e.Encode(item) != nil {
			return
		}
	}
	_, _ = fmt.Fprint(w, "</channel></rss>")
}
