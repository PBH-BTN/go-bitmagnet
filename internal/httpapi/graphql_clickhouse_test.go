package httpapi

import (
	"context"
	"errors"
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
			metrics := gqlMap{"input": gqlMap{"bucketDuration": "hour", "sources": []string{"dht"},
				"startTime": item.FirstSeen.Add(-time.Hour).Format(time.RFC3339), "endTime": item.LastSeen.Add(time.Hour).Format(time.RFC3339)}}
			enqueue := gqlMap{"input": gqlMap{"apisDisabled": true, "batchSize": 5, "chunkSize": 10}}
			compatGraphQL(t, h, enqueueQuery, enqueue, "reader-token", true)
			compatGraphQL(t, h, enqueueQuery, enqueue, "admin-token", mode == "basic")
			compatGraphQL(t, h, queueMetricQuery, nil, "reader-token", true)
			chart := compatGraphQL(t, h, torrentMetricQuery, metrics, "reader-token", mode == "basic")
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
			if !strings.Contains(chart, `"source":"dht"`) || !strings.Contains(chart, `"count":1`) || !strings.Contains(chart, `"updated":false`) {
				t.Fatal(chart)
			}
			if data := compatGraphQL(t, h, queueMetricQuery, nil, "admin-token", false); !strings.Contains(data, `"status":"pending"`) {
				t.Fatal(data)
			}
			if data := compatGraphQL(t, h, jobsQuery, gqlMap{"input": gqlMap{"statuses": []string{"pending"}}}, "admin-token", false); !strings.Contains(data, `"totalCount":1`) {
				t.Fatal(data)
			}
			compatGraphQL(t, h, purgeQuery, gqlMap{"input": gqlMap{"statuses": []string{"pending"}}}, "admin-token", false)
			if data := compatGraphQL(t, h, jobsQuery, gqlMap{"input": gqlMap{}}, "admin-token", false); !strings.Contains(data, `"totalCount":0`) {
				t.Fatal(data)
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
			compatGraphQL(t, h, enqueueQuery, enqueue, "admin-token", false)
			func() {
				workerCtx, stop := context.WithTimeout(ctx, 15*time.Second)
				done := make(chan error, 1)
				go func() { done <- service.RunJobs(workerCtx) }()
				defer func() {
					stop()
					if e := <-done; e != nil && !errors.Is(e, context.Canceled) {
						t.Error(e)
					}
				}()
				for {
					data := compatGraphQL(t, h, `{queue{jobs(input:{limit:1}){items{status processed}}}}`, nil, "admin-token", false)
					if strings.Contains(data, `"status":"processed"`) && strings.Contains(data, `"processed":1`) {
						break
					}
					if workerCtx.Err() != nil || strings.Contains(data, `"status":"failed"`) {
						t.Fatal(data)
					}
					time.Sleep(30 * time.Millisecond)
				}
			}()
			compatGraphQL(t, h, `mutation Reclassify($hash:Hash20!) {torrent {reprocess(input:{infoHashes:[$hash],classifierRematch:true,apisDisabled:true,localSearchDisabled:true})}}`, gqlMap{"hash": item.V1}, "admin-token", false)
			if _, err = service.Manage(ctx, model.Change{Scope: "public", Action: "block", IDs: []string{item.ID}}); err != nil {
				t.Fatal(err)
			}
			if body = compatGraphQL(t, h, q, nil, "reader-token", false); !strings.Contains(body, `"totalCount":0`) || strings.Contains(body, item.Name) {
				t.Fatal(body)
			}
			if feed = rss("t=search"); strings.Contains(feed, "<item>") || strings.Contains(feed, "<error") {
				t.Fatal(feed)
			}
			if data := compatGraphQL(t, h, torrentMetricQuery, metrics, "reader-token", false); !strings.Contains(data, `"buckets":[]`) {
				t.Fatal(data)
			}
			movie := item
			movie.ID, movie.V1 = strings.Repeat("cd", 32), strings.Repeat("23", 20)
			movie.V2 = movie.ID
			movie.ContentType, movie.Name = "movie", "Sample_3DSBS_2025"
			for _, kind := range []string{"meta", "seen", "edit", "health"} {
				insert(kind, movie)
			}
			otherScope := movie
			otherScope.Scope = "i2p"
			insert("meta", otherScope)
			del := `mutation Delete($h:Hash20!){torrent{delete(infoHashes:[$h])}}`
			compatGraphQL(t, h, del, gqlMap{"h": movie.V1}, "reader-token", true)
			if feed = rss("t=movie&cat=2060"); !strings.Contains(feed, movie.Name) {
				t.Fatal(feed)
			}
			compatGraphQL(t, h, del, gqlMap{"h": movie.V1}, "admin-token", false)
			if data, e := db.Search(ctx, model.Search{Scope: "public", Visibility: "all", Hashes: []string{movie.ID}}); e != nil || len(data.Items) != 0 {
				t.Fatal("deleted metadata still present", data, e)
			}
			if data, e := db.Search(ctx, model.Search{Scope: "i2p", Hashes: []string{movie.ID}}); e != nil || len(data.Items) != 1 {
				t.Fatal("wrong scope removed", data, e)
			}
		})
	}
}
