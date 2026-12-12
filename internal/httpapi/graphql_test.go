package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"magnetharvester/internal/model"
)

type compatDB struct {
	fake
	mode    string
	result  model.Result
	changes []model.Change
	queries []model.Search
}

func (d *compatDB) Search(ctx context.Context, p model.Search) (model.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, p)
	d.query = p
	return d.result, nil
}
func (d *compatDB) Stats() model.Stats { return model.Stats{Mode: d.mode, DatabaseOK: true} }
func (d *compatDB) Manage(_ context.Context, c model.Change) (int, error) {
	d.changes = append(d.changes, c)
	return len(c.IDs), nil
}

func compatFixture() *compatDB {
	row := sample("public")
	row.Category = "video"
	row.Sources = []string{"dht", "import"}
	row.Name = "Example.S02E06.1080p.WEB-DL.x265"
	row.FileCount = 2
	row.HasFilesInfo = true
	row.Files = []model.File{{Path: "Episode.mkv", Size: 4932407200}, {Path: "许可.txt", Size: 96}}
	row.Tags = []string{"beta", "我喜欢"}
	row.Media = model.Media{Title: "Example", ContentType: "tv_show", Resolution: "1080p", Codec: "H.265", VideoSource: "WEB-DL", ReleaseGroup: "A&B",
		Year: 2024, Season: 2, Episode: 6, Languages: []string{"en", "zh"}, Genres: []string{"Drama"}, IMDBID: "tt0012345", TMDBID: 348, Overview: "Example synopsis"}
	lc := uint32(5)
	row.Leechers = &lc
	return &compatDB{mode: "full", result: model.Result{Items: []model.Torrent{row}, Total: 11, Facets: map[string][]model.Bucket{
		"content_type": {{Value: "tv_show", Count: 11}}, "year": {{Value: "2024", Count: 4}}, "resolution": {{Value: "1080p", Count: 9}},
		"tag": {{Value: "beta", Count: 3}, {Value: "best", Count: 2}}, "source": {{Value: "dht", Count: 7}},
	}}}
}

func compatGraphQL(t *testing.T, h http.Handler, query string, vars gqlMap, token string, wantError bool) string {
	t.Helper()
	data, err := json.Marshal(gqlMap{"query": query, "variables": vars})
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "POST", "/graphql", string(data), token)
	var result struct {
		Errors []json.RawMessage
		Data   gqlMap
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || (len(result.Errors) > 0) != wantError {
		t.Fatalf("status=%d response=%s", w.Code, w.Body)
	}
	return w.Body.String()
}

func TestGraphQLSearchCompatibility(t *testing.T) {
	d := compatFixture()
	h := New(d, "")
	query := `query Lookup($input: TorrentContentSearchQueryInput!) {
  catalog:torrentContent { page:search(input:$input) { ...Page } }
 }
 fragment Page on TorrentContentSearchResult {
  count:totalCount totalCountIsEstimate hasNextPage
  facets:aggregations { releaseYear { value count } videoResolution{value count} contentType {value count label isEstimate} }
  items {
   infoHash title contentType videoResolution videoCodec videoSource
   content { title source releaseYear externalLinks { metadataSource {key} url } attributes { key value } }
   languages { id name } episodes { label seasons { season episodes } }
   torrent { name tagNames seeders leechers filesStatus magnetUri size sources { name } ...Details }
  }
 }
 fragment Details on Torrent { directory:files {path size index fileType} }`
	vars := gqlMap{"input": gqlMap{
		"queryString": "Example", "page": 3, "limit": 4, "offset": 1, "infoHashes": []string{strings.ToUpper(hash1)},
		"orderBy": []gqlMap{{"field": "size", "descending": true}},
		"facets": gqlMap{
			"videoResolution": gqlMap{"filter": []string{"V1080p"}}, "videoSource": gqlMap{"filter": []string{"WEBDL"}},
			"contentType": gqlMap{"filter": []string{"tv_show"}}, "torrentFileType": gqlMap{"filter": []string{"video"}},
			"torrentTag":    gqlMap{"filter": []string{"beta", "我喜欢"}, "logic": "and"},
			"torrentSource": gqlMap{"filter": []string{"dht", "import"}, "logic": "and"},
			"releaseYear":   gqlMap{"filter": []int{2024, 2023}}, "language": gqlMap{"filter": []string{"en", "zh"}},
			"genre": gqlMap{"filter": []string{"Drama"}, "logic": "and"},
		},
	}}
	body := compatGraphQL(t, h, query, vars, "", false)
	expected := model.Search{Scope: "public", Query: "Example", Category: "video", Sort: "size_desc", Offset: 9, Limit: 4, Hashes: []string{hash1}, Facets: true, IncludeFiles: true,
		ContentType: "tv_show", Genre: "Drama", GenreAll: true, Source: "dht,import", SourceAll: true, Tag: "beta,我喜欢", TagAll: true, Resolution: "1080p", VideoSource: "WEB-DL", Years: []int{2024, 2023}, Language: "en,zh"}
	if len(d.queries) != 1 || !reflect.DeepEqual(d.query, expected) {
		t.Fatalf("query %+v, expected %+v", d.query, expected)
	}
	for _, part := range []string{`"count":11`, `"seeders":0`, `"videoCodec":"x265"`, `"value":"V1080p"`, `"value":2024`,
		`"label":"S02E06"`, `"size":"4932407296"`, `"path":"许可.txt"`, "https://www.themoviedb.org/tv/348", "https://www.imdb.com/title/tt0012345/"} {
		if !strings.Contains(body, part) {
			t.Fatalf("missing %s in %s", part, body)
		}
	}
	body = compatGraphQL(t, h, `{torrentContent { a:search {items {title}} b:search(input:{orderBy:[{field:seeders,descending:true}]}) {items {torrent{size}}} }}`, nil, "", false)
	if len(d.queries) != 3 || d.queries[1].IncludeFiles || d.queries[2].Facets || !strings.Contains(body, `"b":`) {
		t.Fatal(body, d.queries)
	}
}

func TestGraphQLReadBudget(t *testing.T) {
	d := compatFixture()
	h := New(d, "")
	query := `query Check($extra:Boolean!) {
		torrentContent {
			a:search {items {title torrent { files @include(if:$extra) {path} }} ...Facet @include(if:$extra)}
			b:search {items {infoHash} totalCount @skip(if:true)}
		}
	} fragment Facet on TorrentContentSearchResult { aggregations { contentType { count } } }`
	compatGraphQL(t, h, query, gqlMap{"extra": false}, "", false)
	if len(d.queries) != 1 || d.query.IncludeFiles || d.query.Facets {
		t.Fatal(d.queries)
	}
	compatGraphQL(t, h, query, gqlMap{"extra": true}, "", false)
	if len(d.queries) != 3 {
		t.Fatal(d.queries)
	}
	compatGraphQL(t, h, `{torrentContent{a:search{hasNextPage} b:search{hasNextPage} c:search{hasNextPage} d:search{hasNextPage} e:search{hasNextPage}}}`, nil, "", true)
	if len(d.queries) != 3 {
		t.Fatal("over-budget request reached backend")
	}
}

func TestGraphQLFilesAndSuggestions(t *testing.T) {
	d := compatFixture()
	h := New(d, "")
	body := compatGraphQL(t, h, `query Files($h:Hash20!) { torrent {
  files(input:{infoHashes:[$h],limit:1,page:1,orderBy:[{field:size,descending:false}]}){items{index path size} totalCount hasNextPage}
  listSources{sources{key name}}
  suggestTags(input:{prefix:"BE",exclusions:["beta"]}){suggestions{name count}}
 }}`, gqlMap{"h": hash1}, "", false)
	for _, part := range []string{`"hasNextPage":true`, `"index":1`, `"totalCount":2`, `"name":"best"`, `"key":"dht"`} {
		if !strings.Contains(body, part) {
			t.Fatal(part, body)
		}
	}
	if strings.Contains(body, "beta") || len(d.queries) != 2 {
		t.Fatal(body)
	}
}

func TestGraphQLTagMutations(t *testing.T) {
	d := compatFixture()
	h := New(d, "token")
	vars := gqlMap{"infoHashes": []string{hash1, id}, "tagNames": []string{" Favorite "}}
	for field, action := range map[string]string{"setTags": "set_tags", "putTags": "add_tags", "deleteTags": "remove_tags"} {
		query := `mutation Set($infoHashes:[Hash20!]!,$tagNames:[String!]!){torrent{op:` + field + `(infoHashes:$infoHashes,tagNames:$tagNames)}}`
		compatGraphQL(t, h, query, vars, "token", false)
		want := model.Change{Scope: "public", IDs: []string{id}, Action: action, Tags: []string{"Favorite"}}
		if !reflect.DeepEqual(d.changes[len(d.changes)-1], want) {
			t.Fatal(d.changes)
		}
	}
	for _, bad := range []string{
		`mutation { torrent { deleteTags(tagNames:["test"]) } }`,
		`mutation { torrent { deleteTags(infoHashes:["` + hash1 + `"]) } }`,
		`mutation { torrent { putTags(infoHashes:["bad"],tagNames:["test"]) } }`,
		`mutation { torrent { putTags(infoHashes:["` + strings.Repeat("f", 40) + `"],tagNames:["test"]) } }`,
		`mutation { torrent { a:setTags(infoHashes:["` + hash1 + `"],tagNames:[]) b:setTags(infoHashes:["` + hash1 + `"],tagNames:[]) } }`,
		`mutation { torrent { setTags(infoHashes:["` + hash1 + `"],tagNames:["invalid,tag"]) } }`,
	} {
		compatGraphQL(t, h, bad, nil, "token", true)
	}
	if len(d.changes) != 3 {
		t.Fatal(d.changes)
	}
}

func TestGraphQLReader(t *testing.T) {
	db := compatFixture()
	h := NewWithAuth(db, AuthConfig{Token: "admin-token", ReaderToken: "reader-token"})
	query := `mutation Write($hash:Hash20!){alias:torrent{edit:putTags(infoHashes:[$hash],tagNames:["test"])}}`
	compatGraphQL(t, h, query, gqlMap{"hash": hash1}, "reader-token", true)
	if len(db.queries) != 0 || len(db.changes) != 0 {
		t.Fatal("reader reached mutation backend")
	}
	compatGraphQL(t, h, query, gqlMap{"hash": hash1}, "admin-token", false)
	if len(db.changes) != 1 {
		t.Fatal(db.changes)
	}
	db.result.Items[0].Hidden = true
	body := compatGraphQL(t, h, `{ torrentContent { search { items { title } } } }`, nil, "reader-token", false)
	if strings.Contains(body, "Example") || db.query.Visibility != "" {
		t.Fatal(body, db.query)
	}
}

func TestGraphQLBasic(t *testing.T) {
	d := compatFixture()
	d.mode = "basic"
	d.result = model.Result{Items: []model.Torrent{{Scope: "public", Name: "basic sample", V1: hash1, ID: id, TotalSize: 96}}}
	h := New(d, "")
	body := compatGraphQL(t, h, `{torrentContent{search{items{title contentType content{id} publishedAt torrent{filesCount fileType name size magnetUri}}}}}`, nil, "", false)
	for _, part := range []string{`"size":"96"`, `"publishedAt":null`, `"content":null`, `"filesCount":null`, `"fileType":null`, "magnet:?"} {
		if !strings.Contains(body, part) {
			t.Fatal(body)
		}
	}
	compatGraphQL(t, h, `mutation{ torrent{setTags(infoHashes:["`+hash1+`"],tagNames:[])} }`, nil, "", true)
	if len(d.changes) != 0 {
		t.Fatal(d.changes)
	}
}

// Optional compatibility check against the upstream client documents.
// The ordinary test suite is independent of an upstream checkout.
func TestGraphQLUpstreamDocuments(t *testing.T) {
	root := os.Getenv("MH_BITMAGNET_GRAPHQL")
	if root == "" {
		t.Skip("set MH_BITMAGNET_GRAPHQL to bitmagnet/graphql")
	}
	read := func(path string) string {
		data, err := os.ReadFile(filepath.Join(root, path+".graphql"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	h := New(newJobsFixture(t), "")
	for _, tc := range []struct {
		path, fragments string
		vars            gqlMap
	}{
		{"queries/TorrentContentSearch", "TorrentContentSearchResult TorrentContent Content Torrent", gqlMap{"input": gqlMap{"limit": 10, "page": 1, "facets": gqlMap{"contentType": gqlMap{"aggregate": true}}}}},
		{"queries/TorrentFiles", "TorrentFilesQueryResult TorrentFile", gqlMap{"input": gqlMap{"infoHashes": []string{hash1}}}},
		{"queries/TorrentSuggestTags", "", gqlMap{"input": gqlMap{"prefix": "be"}}},
		{"queries/TorrentMetrics", "", gqlMap{"input": gqlMap{"bucketDuration": "day", "sources": []string{"dht"}}}},
		{"queries/QueueJobs", "QueueJobsQueryResult QueueJob", gqlMap{"input": gqlMap{"page": 1, "limit": 20, "orderBy": []gqlMap{{"field": "ran_at", "descending": true}, {"field": "created_at", "descending": true}}}}},
		{"queries/QueueMetrics", "", gqlMap{"input": gqlMap{"bucketDuration": "hour"}}},
		{"queries/HealthCheck", "", nil}, {"queries/Version", "", nil},
		{"mutations/TorrentPutTags", "", gqlMap{"infoHashes": []string{hash1}, "tagNames": []string{"test"}}},
		{"mutations/TorrentSetTags", "", gqlMap{"infoHashes": []string{hash1}, "tagNames": []string{"test"}}},
		{"mutations/TorrentDeleteTags", "", gqlMap{"infoHashes": []string{hash1}, "tagNames": []string{"test"}}},
		{"mutations/TorrentReprocess", "", gqlMap{"input": gqlMap{"infoHashes": []string{hash1}}}},
		{"mutations/TorrentDelete", "", gqlMap{"infoHashes": []string{hash1}}},
		{"mutations/QueueEnqueueReprocessTorrentsBatch", "", gqlMap{"input": gqlMap{"purge": false, "apisDisabled": true, "contentTypes": []any{"movie", nil}}}},
		{"mutations/QueuePurgeJobs", "", gqlMap{"input": gqlMap{"statuses": []string{"pending"}}}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			q := read(tc.path)
			for _, name := range strings.Fields(tc.fragments) {
				q += read("fragments/" + name)
			}
			compatGraphQL(t, h, q, tc.vars, "", false)
		})
	}
}
