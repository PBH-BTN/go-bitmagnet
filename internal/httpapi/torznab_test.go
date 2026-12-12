package httpapi

import (
	"encoding/xml"
	"strings"
	"testing"

	"magnetharvester/internal/model"
)

func TestTorznabTV(t *testing.T) {
	db := compatFixture()
	for _, bad := range []model.Torrent{{Scope: "public", Private: true}, {Scope: "i2p"}, {Scope: "public", Hidden: true}, {Scope: "public", Blocked: true}} {
		bad.V1, bad.Name = hash1, "do not publish"
		db.result.Items = append(db.result.Items, bad)
	}
	db.result.HasMore = true
	h := New(db, "s")
	w := request(h, "GET", "/torznab/api?t=tvsearch&cat=5040&imdbid=0012345&tmdbid=348&season=02&ep=6&limit=200&offset=8&visibility=all", "", "s")
	p := db.query
	if !p.PublicOnly || p.Scope != "public" || p.Visibility != "" || p.ContentType != "tv_show" || p.IMDBID != "tt0012345" || p.TMDBID != 348 || p.Season != 2 || p.Episode != 6 || p.Offset != 8 || p.Limit != 100 ||
		len(p.AnyOf) != 1 || p.AnyOf[0].Resolution != hdRes || p.AnyOf[0].ContentType != "tv_show" || p.Facets || p.IncludeFiles || len(db.queries) != 1 {
		t.Fatalf("search %+v", p)
	}
	var data struct {
		Items []struct {
			Attrs     []attribute `xml:"attr"`
			Guid      rssGUID     `xml:"guid"`
			Enclosure enclosure   `xml:"enclosure"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Items) != 1 || !strings.Contains(w.Body.String(), `offset="8" total="10"`) {
		t.Fatal(w.Body, err)
	}
	item := data.Items[0]
	if item.Guid.IsPermaLink || item.Guid.Value != "urn:btih:"+hash1 || item.Enclosure.Length != 4932407296 || !strings.HasPrefix(item.Enclosure.URL, "magnet:?xt=urn:btih:"+hash1) {
		t.Fatal(item)
	}
	got := map[string]string{}
	for _, a := range item.Attrs {
		got[a.Name] = a.Value
	}
	for name, value := range map[string]string{"category": "5040", "magneturl": item.Enclosure.URL, "files": "2", "seeders": "0", "leechers": "5", "peers": "5", "imdb": "0012345", "tmdb": "348", "year": "2024", "resolution": "1080p", "team": "A&B", "video": "H.265", "season": "2", "episode": "6"} {
		if got[name] != value {
			t.Fatalf("%s=%q, want %q", name, got[name], value)
		}
	}
}

func TestTorznabModes(t *testing.T) {
	d := compatFixture()
	h := New(d, "")
	get := func(q string) string { return request(h, "GET", "/torznab?"+q, "", "").Body.String() }
	caps := get("t=caps")
	for _, field := range []string{`<movie-search available="yes"`, `<tv-search available="yes"`, `<book-search available="yes"`, `<music-search available="yes"`, `<subcat id="5045"`} {
		if !strings.Contains(caps, field) {
			t.Fatal(field, caps)
		}
	}
	for q, want := range map[string]string{"t=movie&year=2024&imdbid=tt1234567": "movie", "t=audio": "music", "t=music&cat=3000": "music", "t=book&cat=7030": "ebook,comic,audiobook"} {
		if body := get(q); d.query.ContentType != want || !strings.Contains(body, "<rss") {
			t.Fatal(q, d.query, body)
		}
	}
	get("t=search&cat=2030,5045&cat=7030")
	if a := d.query.AnyOf; len(a) != 3 || a[0].ContentType != "movie" || a[0].Resolution != sdRes || a[1].ContentType != "tv_show" || a[1].Resolution != uhdRes || a[2].ContentType != "comic" {
		t.Fatal(d.query)
	}
	n := len(d.queries)
	for _, q := range []string{"t=movie&tmdbid=x", "t=movie&imdbid=tt", "t=tvsearch&season=-1", "t=tvsearch&ep=4&episode=6", "t=tvsearch&ep=0", "t=movie&cat=bad", "t=music&cat=9999", "t=search&scope=i2p", "t=tvsearch&offset=-1"} {
		if !strings.Contains(get(q), `code="201"`) {
			t.Fatal(q)
		}
	}
	if !strings.Contains(get("t=notallowed"), `code="202"`) || len(d.queries) != n {
		t.Fatal(d.queries)
	}
}

func TestTorznabExtendedSearch(t *testing.T) {
	db := compatFixture()
	row := &db.result.Items[0]
	row.ContentType = "movie"
	row.Name = "Example_3DSBS_2024"
	h := New(db, "")
	get := func(q string) string { return request(h, "GET", "/torznab/api?"+q, "", "").Body.String() }
	if feed := get("t=movie&cat=2060"); !strings.Contains(feed, `name="category" value="2060"`) || len(db.query.AnyOf) != 1 || !db.query.AnyOf[0].Video3D {
		t.Fatal(feed, db.query)
	}
	if data := compatGraphQL(t, h, `{torrentContent{search{items{video3d}}}}`, nil, "", false); !strings.Contains(data, `"video3d":"V3DSBS"`) {
		t.Fatal(data)
	}
	row.Name = "Example_3DModel"
	if strings.Contains(get("t=search"), `name="category" value="2060"`) {
		t.Fatal("partial token classified as 3D")
	}
	for q, want := range map[string]string{"t=audio&artist=Artist&album=Album": "Artist Album", "t=book&author=Author&title=Title": "Author Title", "t=music&q=Song&album=Album": "Song"} {
		if feed := get(q); !strings.Contains(feed, "<rss") || db.query.Query != want {
			t.Fatal(feed, db.query)
		}
	}
	for _, q := range []string{"t=tvsearch&tvdbid=123", "t=tvsearch&ep=1&ep=2", "t=movie&imdbid=123&imdbid=222", "t=search&scope=public&scope=i2p"} {
		if feed := get(q); !strings.Contains(feed, `code="201"`) {
			t.Fatal(feed)
		}
	}
}

func TestTorznabBasic(t *testing.T) {
	db := compatFixture()
	db.mode = "basic"
	db.result.Items = []model.Torrent{{Scope: "public", Name: "Example", V1: hash1, ID: hash1, TotalSize: 234}}
	h := New(db, "")
	caps := request(h, "GET", "/torznab?t=caps", "", "").Body.String()
	if strings.Contains(caps, "tv-search") || !strings.Contains(caps, `supportedParams="q"`) {
		t.Fatal(caps)
	}
	if body := request(h, "GET", "/torznab?t=movie", "", "").Body.String(); !strings.Contains(body, `code="201"`) {
		t.Fatal(body)
	}
	body := request(h, "GET", "/torznab?t=search&q=Example", "", "").Body.String()
	if !strings.Contains(body, "urn:btih:"+hash1) || strings.Contains(body, "<pubDate") || strings.Contains(body, "category") || strings.Contains(body, "seeders") {
		t.Fatal(body)
	}
}
