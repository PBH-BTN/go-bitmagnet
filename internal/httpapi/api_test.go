package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"magnetharvester/internal/model"
)

const (
	hash1   = "443c7602b4fde83d1154d6d9da48808418b181b6"
	id      = "2e81294a206c43808ae7afb55a303d0f1c3f37206384344892364da54356db6a"
	example = "Ubuntu & Linux <23.04> · 桌面版"
)

type fake struct {
	mu          sync.Mutex
	query       model.Search
	rows        []model.Import
	unavailable bool
	busyAt      int
}

func sample(scope string) model.Torrent {
	seeders := uint32(0)
	return model.Torrent{
		ID: id, V1: hash1, Name: example, Category: "software", TotalSize: 4932407296,
		Scope: scope, FileCount: 1, Files: []model.File{{Path: "ubuntu-23.04-desktop-amd64.iso", Size: 4932407296}},
		FirstSeen: time.Unix(1720000041, 0), LastSeen: time.Unix(1720000390, 0), Source: "import", Seeders: &seeders,
	}
}

func (f *fake) Search(_ context.Context, p model.Search) (model.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.query = p
	if f.unavailable {
		return model.Result{}, errors.New("secret value")
	}
	t := sample(p.Scope)
	if p.Query != "" && !strings.Contains(strings.ToLower(t.Name), strings.ToLower(p.Query)) {
		return model.Result{}, nil
	}
	return model.Result{Items: []model.Torrent{t}}, nil
}
func (f *fake) Detail(_ context.Context, scope, hash string) (model.Torrent, error) {
	if hash != id && hash != hash1 {
		return model.Torrent{}, model.ErrNotFound
	}
	return sample(scope), nil
}
func (f *fake) Import(_ context.Context, m model.Import) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busyAt == len(f.rows)+1 {
		return model.ErrBusy
	}
	f.rows = append(f.rows, m)
	return nil
}
func (f *fake) Stats() model.Stats {
	return model.Stats{StartedAt: time.Unix(1720000040, 0), DatabaseOK: !f.unavailable,
		Discovered: 9876, Written: 234, Batches: 3, Imported: 19, Pending: 31, CacheHits: 5, Routes: map[string]string{"dht": "direct", "metadata": "socks5"}}
}

func request(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestCatalog(t *testing.T) {
	db := &fake{}
	h := New(db, "private")
	for _, path := range []string{"/api/search?apikey=private", "/api/status", "/api/torrents/" + id, "/metrics"} {
		if w := request(h, "GET", path, "", ""); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	w := request(h, "GET", "/api/search?scope=i2p&q=Ubuntu&category=software&sort=size_desc&limit=12&offset=24&min_size=1024&max_size=9999999999", "", "private")
	expected := model.Search{Scope: "i2p", Query: "Ubuntu", Category: "software", Sort: "size_desc", Limit: 12, Offset: 24, MinSize: 1024, MaxSize: 9999999999}
	if w.Code != 200 || !reflect.DeepEqual(db.query, expected) {
		t.Fatal(w.Code, db.query, w.Body)
	}
	for _, v := range []string{"limit=101", "offset=-1", "max_size=4&min_size=5", "scope=all", "sort=1", "category=unknown"} {
		if w = request(h, "GET", "/api/search?"+v, "", "private"); w.Code != 400 {
			t.Fatal(v, w.Code)
		}
	}
	if w = request(h, "GET", "/api/torrents/"+id+"?scope=i2p", "", "private"); w.Code != 200 || !strings.Contains(w.Body.String(), `"scope":"i2p"`) {
		t.Fatal(w.Code, w.Body)
	}
	if w = request(h, "GET", "/api/torrents/"+strings.Repeat("f", 40), "", "private"); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if w = request(h, "GET", "/api/torrents/1", "", "private"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	db.unavailable = true
	if w = request(h, "GET", "/api/search", "", "private"); w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestUpload(t *testing.T) {
	db := &fake{}
	h := New(db, "")
	line := `{"infoHash":"` + hash1 + `","name":"Ubuntu","source":"archive","size":4932407296,"videoCodec":"x264"}`
	link := "magnet:?xt=urn:btih:" + hash1
	w := request(h, "POST", "/import?scope=i2p", line+"\nBAD\n"+link, "")
	var got receipt
	if w.Code != 207 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Accepted != 2 || got.Rejected != 1 || got.Errors[0].Line != 2 {
		t.Fatal(w.Code, w.Body)
	}
	m := db.rows[0]
	if m.Hash != hash1 || m.TotalSize != 4932407296 || m.Source != "archive" || m.Hint == nil || m.Hint.VideoCodec != "x264" || db.rows[1].Magnet != link || db.rows[1].Scope != "i2p" {
		t.Fatal(db.rows)
	}
	raw := `d4:infod6:lengthi1e4:name1:a12:piece lengthi16384e6:pieces20:01234567890123456789ee`
	if w = request(h, "POST", "/api/import", raw, ""); w.Code != 202 || string(db.rows[2].Torrent) != raw {
		t.Fatal(w.Body)
	}
	db.busyAt = 5
	w = request(h, "POST", "/import", line+"\n"+line+"\n"+line, "")
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"resume_line":2`) || !strings.Contains(w.Body.String(), `"accepted":1`) {
		t.Fatal(w.Code, w.Body)
	}
	if w = request(h, "POST", "/import", `{"infoHash":"1234"}`, ""); w.Code != 422 {
		t.Fatal(w.Code)
	}
	req := httptest.NewRequest("POST", "/import", strings.NewReader(link))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestMultipartAndLimits(t *testing.T) {
	db := &fake{}
	h := New(db, "secret")
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "example.torrent")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("d4:infod6:lengthi1e4:name4:test12:piece lengthi16384e6:pieces20:01234567890123456789ee")
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/import?scope=public", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("X-API-Key", "secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 202 || len(db.rows) != 1 || !bytes.Equal(db.rows[0].Torrent, data) {
		t.Fatal(w.Code, w.Body)
	}
	lines := "magnet:?xt=urn:btih:" + hash1 + "\n" + strings.Repeat("x", maxLine+1)
	w = request(h, "POST", "/api/import", lines, "secret")
	var result receipt
	if w.Code != 413 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Accepted != 1 || result.ResumeLine != 2 {
		t.Fatal(w.Code, w.Body)
	}
	for _, path := range []string{"/import", "/api/import"} {
		if w = request(h, "POST", path, lines, ""); w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
}

func TestXML(t *testing.T) {
	db := &fake{}
	h := New(db, "private")
	tests := []struct{ path, match string }{
		{"/torznab?t=caps", `code="100"`},
		{"/torznab?t=caps&apikey=private", `supportedParams="q,cat"`},
		{"/torznab/api?apikey=private&t=search&scope=i2p", `code="201"`},
		{"/torznab/api?apikey=private&t=search&cat=2000,4000", `name="seeders" value="0"`},
	}
	for _, test := range tests {
		w := request(h, "GET", test.path, "", "")
		if !strings.Contains(w.Body.String(), test.match) {
			t.Fatal(w.Body)
		}
		decoder := xml.NewDecoder(bytes.NewReader(w.Body.Bytes()))
		for {
			_, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err, w.Body)
			}
		}
	}
	if filters := db.query.AnyOf; len(filters) != 2 || filters[0].ContentType != "movie" || filters[1].ContentType != "software,game" {
		t.Fatal(db.query)
	}
	hidden := sample("i2p")
	if magnet(hidden) != "" {
		t.Fatal("I2P metadata exposed")
	}
	hidden = sample("public")
	hidden.Private = true
	if magnet(hidden) != "" {
		t.Fatal("private metadata exposed")
	}
}

func TestGraphQL(t *testing.T) {
	db := &fake{}
	body := `{"query":"query Find($input:TorrentContentSearchQueryInput) {torrentContent {search(input:$input) {hasNextPage items {infoHash torrent {size name}}}}}","variables":{"input":{"queryString":"Linux","limit":5}}}`
	w := request(New(db, ""), "POST", "/graphql", body, "")
	if w.Code != 200 || db.query.Query != "Linux" || db.query.Limit != 5 || !strings.Contains(w.Body.String(), "4932407296") || !strings.Contains(w.Body.String(), hash1) {
		t.Fatal(w.Code, w.Body, db.query)
	}
}

func TestMetricsAndEmbeddedUI(t *testing.T) {
	db := &fake{unavailable: true}
	h := NewMetrics(db, "")
	for path, status := range map[string]int{"/healthz": 200, "/readyz": 503, "/api/status": 404, "/": 404} {
		if w := request(h, "GET", path, "", ""); w.Code != status {
			t.Fatal(path, w.Code)
		}
	}
	if w := request(h, "GET", "/metrics", "", ""); !strings.Contains(w.Body.String(), "magnetharvester_written_total 234") {
		t.Fatal(w.Body)
	}
	ui := New(db, "private")
	index := request(ui, "GET", "/", "", "")
	matches := regexp.MustCompile(`(?:src|href)="(/assets/[^"]+)"`).FindAllStringSubmatch(index.Body.String(), -1)
	if index.Code != 200 || len(matches) < 3 {
		t.Fatal(index.Code, index.Body)
	}
	for _, m := range matches {
		if w := request(ui, "GET", m[1], "", ""); w.Code != 200 || w.Body.Len() < 40 {
			t.Fatal(m, w.Code)
		}
	}
}

// Opt into a local headless browser check using npm test in web/.
func TestBrowser(t *testing.T) {
	if os.Getenv("MH_BROWSER_TEST") != "1" {
		t.Skip("run npm test in web/")
	}
	server := httptest.NewServer(New(&fake{}, "fixture-token"))
	defer server.Close()
	cmd := exec.Command("node", "web/tests/browser.mjs", server.URL)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
