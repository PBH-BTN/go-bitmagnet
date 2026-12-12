package httpapi

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

var categories = []struct{ key, id, title string }{
	{"video", "2000", "Video"},
	{"audio", "3000", "Audio"},
	{"software", "4000", "PC"},
	{"book", "7000", "Books"},
	{"other", "8000", "Other"},
	{"image", "100001", "Images"},
}

func magnet(t model.Torrent) string {
	if t.Private || t.Scope == "i2p" {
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
	GUID       string      `xml:"guid"`
	Link       string      `xml:"link"`
	Size       uint64      `xml:"size"`
	PubDate    string      `xml:"pubDate,omitempty"`
	Category   string      `xml:"category"`
	Attachment enclosure   `xml:"enclosure"`
	Attrs      []attribute `xml:"torznab:attr"`
}

func (a api) torznab(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	q := r.URL.Query()
	switch q.Get("t") {
	case "caps":
		_, _ = fmt.Fprint(w, xml.Header, `<caps><server title="MagnetHarvester"/><limits max="100" default="25"/><searching><search available="yes" supportedParams="q,cat"/><movie-search available="no"/><tv-search available="no"/></searching><categories>`)
		for _, c := range categories {
			_, _ = fmt.Fprintf(w, `<category id="%s" name="%s"/>`, c.id, c.title)
		}
		_, _ = fmt.Fprint(w, "</categories></caps>")
		return
	case "search", "":
	default:
		xmlError(w, 202, "Unsupported function")
		return
	}
	p, err := searchArgs(q)
	if err != nil || p.Scope != "public" {
		xmlError(w, 201, "Invalid parameters")
		return
	}
	if ids := q.Get("cat"); ids != "" {
		var selected []string
		for _, c := range categories {
			for _, id := range strings.Split(ids, ",") {
				if c.id == id {
					selected = append(selected, c.key)
					break
				}
			}
		}
		if len(selected) == 0 {
			xmlError(w, 201, "Unsupported category")
			return
		}
		p.Category = strings.Join(selected, ",")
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
		uri := magnet(t)
		if uri == "" {
			continue
		}
		row := feedItem{
			Title: t.Name, GUID: "urn:sha256:" + t.ID, Link: uri, Size: t.TotalSize,
			Attachment: enclosure{uri, t.TotalSize, "application/x-bittorrent"},
			Attrs:      []attribute{{"magneturl", uri}, {"size", strconv.FormatUint(t.TotalSize, 10)}},
		}
		if !t.FirstSeen.IsZero() {
			row.PubDate = t.FirstSeen.UTC().Format(time.RFC1123Z)
		}
		for _, c := range categories {
			if c.key == t.Category {
				row.Category = c.title
				row.Attrs = append(row.Attrs, attribute{"category", c.id})
				break
			}
		}
		if t.V1 != "" {
			row.Attrs = append(row.Attrs, attribute{"infohash", t.V1})
		}
		if t.Seeders != nil {
			row.Attrs = append(row.Attrs, attribute{"seeders", fmt.Sprint(*t.Seeders)})
		}
		if t.Leechers != nil {
			row.Attrs = append(row.Attrs, attribute{"leechers", fmt.Sprint(*t.Leechers)})
		}
		if t.Leechers != nil && t.Seeders != nil {
			row.Attrs = append(row.Attrs, attribute{"peers", fmt.Sprint(uint64(*t.Seeders) + uint64(*t.Leechers))})
		}
		items = append(items, row)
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
