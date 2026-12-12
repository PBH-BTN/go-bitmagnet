package httpapi

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"magnetharvester/internal/config"
	"magnetharvester/internal/ingest"
	"magnetharvester/internal/model"
	"magnetharvester/internal/storage/clickhouse"
)

// Opt into an isolated native-driver integration test using the same disposable
// ClickHouse endpoint as the storage tests. No crawler or external metadata API.
func TestGraphQLTorznabClickHouse(t *testing.T) {
	addr := os.Getenv("MH_TEST_CH_ADDRESS")
	if addr == "" {
		t.Skip("set MH_TEST_CH_ADDRESS for integration")
	}
	for _, mode := range []string{"full", "basic"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cfg := config.Defaults()
			cfg.Mode = mode
			cfg.ClickHouse.Basic = mode == "basic"
			cfg.ClickHouse.Address = addr
			cfg.ClickHouse.Password = os.Getenv("MH_TEST_CH_PASSWORD")
			cfg.ClickHouse.Database = fmt.Sprintf("mh_compat_%d", time.Now().UnixNano())
			cfg.Writer.WAL.Directory = t.TempDir()
			base, err := ch.Open(&ch.Options{Addr: []string{addr}, Auth: ch.Auth{Database: "default", Username: cfg.ClickHouse.Username, Password: cfg.ClickHouse.Password}})
			if err != nil {
				t.Fatal(err)
			}
			defer base.Close()
			if err = base.Exec(ctx, "CREATE DATABASE "+cfg.ClickHouse.Database); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
				defer stop()
				if err := base.Exec(cleanup, "DROP DATABASE "+cfg.ClickHouse.Database+" SYNC"); err != nil {
					t.Error(err)
				}
			}()
			if err = clickhouse.Migrate(ctx, cfg.ClickHouse); err != nil {
				t.Fatal(err)
			}
			db, err := clickhouse.Open(cfg.ClickHouse)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			service, err := ingest.Open(cfg, db)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := service.Close(ctx); err != nil {
					t.Error(err)
				}
			}()
			h := NewWithAuth(service, AuthConfig{Token: "admin-token", ReaderToken: "reader-token"})
			item := compatFixture().result.Items[0]
			item.Revision = 1
			item.V2 = item.ID
			insert := func(kind string, rows ...model.Torrent) {
				t.Helper()
				if err := db.Insert(ctx, kind, rows); err != nil {
					t.Fatal(err)
				}
			}
			insert("meta", item)
			insert("meta", item)
			hidden := item
			hidden.Scope = "i2p"
			hidden.Name = "other network"
			insert("meta", hidden)
			if mode == "full" {
				insert("seen", item)
				other := item
				other.Source = "dht"
				insert("seen", other)
				insert("health", item)
				insert("edit", item)
			}
			mutation := `mutation {torrent {putTags(infoHashes:["` + hash1 + `"], tagNames:["via-graphql"])}}`
			compatGraphQL(t, h, mutation, nil, "reader-token", true)
			compatGraphQL(t, h, mutation, nil, "admin-token", mode == "basic")
			q := `{torrentContent {search(input:{infoHashes:["` + hash1 + `"]}) {
    totalCount items {title publishedAt contentType torrent {name size filesStatus magnetUri tagNames}}
   }}}`
			body := compatGraphQL(t, h, q, nil, "reader-token", false)
			if !strings.Contains(body, `"totalCount":1`) || !strings.Contains(body, item.Name) || strings.Contains(body, hidden.Name) {
				t.Fatal(body)
			}
			rss := func(s string) string {
				return request(h, "GET", "/torznab/api?apikey=reader-token&"+s, "", "").Body.String()
			}
			if mode == "basic" {
				if !strings.Contains(body, `"publishedAt":null`) || !strings.Contains(body, `"contentType":null`) {
					t.Fatal(body)
				}
				feed := rss("t=search&q=Example")
				if !strings.Contains(feed, item.Name) || strings.Contains(feed, "category") || strings.Contains(feed, "pubDate") {
					t.Fatal(feed)
				}
				return
			}
			if !strings.Contains(body, "via-graphql") || !strings.Contains(body, `"filesStatus":"multi"`) {
				t.Fatal(body)
			}
			body = compatGraphQL(t, h, `{torrentContent {search(input:{
    orderBy:[{field:name,descending:true}]
    facets: {contentType:{filter:[tv_show]},torrentTag:{logic:and,filter:["via-graphql","beta"]},
     torrentSource:{logic:and,filter:["dht","import"]},genre:{logic:and,filter:["Drama"]},
     releaseYear:{filter:[2023,2024]},videoResolution:{filter:[V1080p]},videoSource:{filter:[WEBDL]},videoCodec:{filter:[x265]}}
   }){totalCount aggregations{torrentSource{value count}} items{torrent{files{path}}}}}}`, nil, "reader-token", false)
			if !strings.Contains(body, `"totalCount":1`) || !strings.Contains(body, "Episode.mkv") || !strings.Contains(body, `"value":"dht"`) {
				t.Fatal(body)
			}
			feed := rss("t=tvsearch&cat=2030,5040&imdbid=0012345&tmdbid=348&season=2&ep=6")
			if !strings.Contains(feed, item.Name) || !strings.Contains(feed, `name="category" value="5040"`) {
				t.Fatal(feed)
			}
			if feed = rss("t=search&cat=2040,5045"); strings.Contains(feed, "<item>") || strings.Contains(feed, "<error") {
				t.Fatal(feed)
			}
			if _, err = service.Manage(ctx, model.Change{Scope: "public", Action: "block", IDs: []string{item.ID}}); err != nil {
				t.Fatal(err)
			}
			if body = compatGraphQL(t, h, q, nil, "reader-token", false); !strings.Contains(body, `"totalCount":0`) || strings.Contains(body, item.Name) {
				t.Fatal(body)
			}
			if feed = rss("t=search"); strings.Contains(feed, "<item>") || strings.Contains(feed, "<error") {
				t.Fatal(feed)
			}
		})
	}
}
