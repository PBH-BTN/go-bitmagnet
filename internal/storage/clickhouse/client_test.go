package clickhouse

import (
	"context"
	"fmt"
	"magnetharvester/internal/model"
	"os"
	"strings"
	"testing"
	"time"
)

// Creates a unique test database. Set MH_TEST_CH_ADDRESS to a disposable server.
func TestClickHouse(t *testing.T) {
	address := os.Getenv("MH_TEST_CH_ADDRESS")
	if address == "" {
		t.Skip("set MH_TEST_CH_ADDRESS for integration")
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	cfg := DefaultConfig()
	cfg.Address = address
	cfg.Password = os.Getenv("MH_TEST_CH_PASSWORD")
	cfg.Database = fmt.Sprintf("mh_test_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	c, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer func() {
		if e := c.conn.Exec(ctx, "DROP DATABASE "+cfg.Database+" SYNC"); e != nil {
			t.Error(e)
		}
	}()
	if err = Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	a := model.Torrent{Scope: "public", ID: strings.Repeat("ab", 32), V1: strings.Repeat("01", 20), Name: "Linux 测试_100%", TotalSize: 30, Category: "software", FileCount: 2, Files: []model.File{{Path: "a", Size: 10}, {Path: "b", Size: 20}}, Source: "dht", FirstSeen: time.Unix(100, 0), LastSeen: time.Unix(101, 0)}
	a.V2 = a.ID
	b := a
	b.ID = strings.Repeat("cd", 32)
	b.V1 = ""
	b.V2 = b.ID
	b.Name = "Linux test"
	b.FirstSeen = time.Unix(150, 0)
	b.LastSeen = b.FirstSeen
	insert := func(k string, items ...model.Torrent) {
		t.Helper()
		if e := c.Insert(ctx, k, items); e != nil {
			t.Fatal(e)
		}
	}
	insert("meta", a, b)
	insert("seen", a, b)
	old := a
	old.Files = a.Files[:1]
	old.FirstSeen = time.Unix(50, 0)
	old.LastSeen = time.Unix(55, 0)
	insert("meta", old)
	insert("seen", old)
	n := uint32(13)
	a.Seeders = &n
	a.Leechers = &n
	insert("health", a)
	a.Hint = &model.Hint{Title: "external", ImportID: "import-one", ContentType: "movie"}
	insert("hint", a)
	var hintTitle string
	if err = c.conn.QueryRow(ctx, "SELECT JSONExtractString(attributes,'title') FROM torrent_hints WHERE import_id='import-one'").Scan(&hintTitle); err != nil || hintTitle != "external" {
		t.Fatal(err, hintTitle)
	}
	for _, hash := range []string{a.V1, a.ID} {
		got, e := c.Detail(ctx, "public", hash)
		if e != nil || len(got.Files) != 2 || got.ID != a.ID || got.V1 != a.V1 || got.V2 != a.ID || got.FirstSeen.Unix() != 50 || got.LastSeen.Unix() != 101 || got.Seeders == nil || *got.Seeders != 13 {
			t.Fatalf("detail %+v: %v", got, e)
		}
	}
	if _, e := c.Detail(ctx, "i2p", a.ID); e != model.ErrNotFound {
		t.Fatal(e)
	}
	for _, s := range []string{"测试", "%", "_", "\"Linux 测试\"", a.V1} {
		r, e := c.Search(ctx, model.Search{Query: s, Category: "video,software"})
		if e != nil || len(r.Items) != 1 || r.Items[0].ID != a.ID {
			t.Fatalf("query %q: %+v %v", s, r, e)
		}
	}
	r, e := c.Search(ctx, model.Search{Query: "LINUX", Limit: 1})
	if e != nil || !r.HasMore || len(r.Items) != 1 || r.Items[0].ID != b.ID {
		t.Fatalf("latest: %+v %v", r, e)
	}
	a.Media = model.Media{Title: "Example Series", ContentType: "tv_show", Year: 2024, Season: 1, Episode: 2, Languages: []string{"en", "zh"}, Genres: []string{"Drama"}, Resolution: "1080p", Codec: "H.265", VideoSource: "WEB-DL", TMDBID: 345}
	a.Revision = 4
	a.Tags = []string{"中文", "Test"}
	insert("edit", a)
	for _, s := range []model.Search{
		{Hashes: []string{a.ID, b.V2}, Tag: "中文,Test", TagAll: true, Facets: true, Source: "dht", Genre: "Drama", Year: 2024, Language: "zh", MinSeeders: 2},
		{Query: "Series -nonexistent", ContentType: "tv_show", Season: 1, Episode: 2, Resolution: "1080p", Codec: "H.265", TMDBID: 345},
		{Query: "b", Files: true, Hashes: []string{a.V1, b.ID}, AnyOf: []model.Filter{{ContentType: "movie"}, {Resolution: "1080p"}}},
		{Sort: "id", AfterID: strings.Repeat("00", 32), ContentType: "tv_show", PublicOnly: true, EnrichBefore: 1},
	} {
		r, e := c.Search(ctx, s)
		if e != nil || len(r.Items) != 1 || r.Items[0].ID != a.ID || r.Items[0].Title != "Example Series" || r.Items[0].Year != 2024 {
			t.Fatalf("advanced %+v: %+v %v", s, r, e)
		}
		if s.Facets && (r.Total != 1 || len(r.Facets["tag"]) != 2 || len(r.Facets["language"]) != 2 || len(r.Facets["source"]) != 1) {
			t.Fatalf("facets %+v", r)
		}
	}
	a.Revision = 6
	a.Blocked = true
	insert("edit", a)
	a.Revision = 5
	a.Blocked = false
	insert("edit", a)
	insert("meta", a)
	if _, e := c.Detail(ctx, "public", a.V1); e != model.ErrNotFound {
		t.Fatalf("blocked result %v", e)
	}
	if list, e := c.Blocked(ctx); e != nil || len(list) != 1 || list[0].V1 != a.V1 || list[0].V2 != a.ID {
		t.Fatal("blocklist", list, e)
	}
	if r, e := c.Search(ctx, model.Search{Visibility: "blocked", Facets: true}); e != nil || r.Total != 1 || !r.Items[0].Blocked {
		t.Fatal(r, e)
	}
	mquery := model.MetricQuery{StartTime: time.Unix(0, 0), EndTime: time.Unix(6000, 0), BucketDuration: "minute", Sources: []string{"dht"}}
	b.LastSeen = time.Unix(4000, 0)
	insert("seen", b)
	buckets, err := c.TorrentMetrics(ctx, mquery)
	if err != nil || len(buckets) != 1 || buckets[0].Count != 1 || !buckets[0].Updated || buckets[0].Bucket.Unix() != 3960 {
		t.Fatal("metrics", buckets, err)
	}
	other := a
	other.Scope = "i2p"
	other.Name = "Demo_3DSBS.iso"
	other.EnrichedAt = 1 << 62
	insert("meta", other)
	if result, e := c.Search(ctx, model.Search{Scope: "i2p", AnyOf: []model.Filter{{Video3D: true}}, CreatedBefore: time.Now()}); e != nil || len(result.Items) != 1 || len(result.Items[0].Tags) != 2 || result.Items[0].EnrichedAt != other.EnrichedAt {
		t.Fatal(result, e)
	}
	if err := c.Delete(ctx, []model.Torrent{a}); err != nil {
		t.Fatal("delete", err)
	}
	for _, table := range []string{"torrent_meta", "torrent_alias_v1", "torrent_health", "torrent_edits", "torrent_seen", "torrent_hints"} {
		var count uint64
		expr := "torrent_id=unhex(?)"
		if table == "torrent_hints" {
			expr = "hash=?"
		}
		if err := c.conn.QueryRow(ctx, "SELECT count() FROM "+table+" WHERE scope='public' AND "+expr, a.ID).Scan(&count); err != nil || count != 0 {
			t.Fatal(table, count, err)
		}
	}
	if _, e := c.Detail(ctx, "i2p", a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Detail(ctx, "public", b.ID); e != nil {
		t.Fatal(e)
	}
}
