package httpapi

import (
	"encoding/json"
	"golang.org/x/crypto/bcrypt"
	"magnetharvester/internal/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSessionPermissions(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWithAuth(&fake{}, AuthConfig{PasswordHash: string(hash), ReaderPassword: "readonly", Token: "admin-token", ReaderToken: "reader-token", SecureCookie: true})
	for _, p := range []string{"/api/search", "/metrics", "/api/export", "/api/status", "/api/torrents/" + id} {
		if request(h, "GET", p, "", "").Code != 401 {
			t.Fatal(p)
		}
	}
	if w := request(h, "POST", "/api/session", `{"username":"admin","password":"bad"}`, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := request(h, "POST", "/api/session", `{"username":"admin","password":"correct"}`, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"admin"`) {
		t.Fatal(w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 43200 {
		t.Fatal("cookie flags")
	}
	check := func(method, path string, want int) {
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(c)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatal(path, out.Code, want)
		}
	}
	check("GET", "/api/search", 200)
	check("DELETE", "/api/session", 200)
	check("GET", "/api/search", 401)
	w = request(h, "POST", "/api/session", `{"username":"reader","password":"readonly"}`, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"reader"`) {
		t.Fatal(w.Code, w.Body)
	}
	c = w.Result().Cookies()[0]
	for _, p := range []string{"/api/import", "/api/manage", "/import"} {
		check("POST", p, 403)
		if request(h, "POST", p, "", "reader-token").Code != 403 {
			t.Fatal(p)
		}
	}
	check("GET", "/api/search?visibility=all", 403)
	check("GET", "/api/export?visibility=blocked", 403)
	check("GET", "/api/export", 200)
	if request(h, "GET", "/api/search", "", "reader-token").Code != 200 {
		t.Fatal("reader denied")
	}
	if request(h, "GET", "/api/search?visibility=hidden", "", "admin-token").Code != 200 {
		t.Fatal("admin denied")
	}
	r := httptest.NewRequest("POST", "/api/session", strings.NewReader(`{"username":"reader","password":"readonly"}`))
	r.Header.Set("Origin", "https://unrelated.invalid")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin login", w.Code)
	}
}
func TestLoginLimitAndExpiry(t *testing.T) {
	h := NewWithAuth(&fake{}, AuthConfig{Password: "x"})
	for i := 0; i <= 10; i++ {
		w := request(h, "POST", "/api/session", "{}", "")
		if i < 10 && w.Code != 401 || i == 10 && w.Code != 429 {
			t.Fatal(i, w.Code)
		}
	}
	x := newAccess(AuthConfig{Password: "x"})
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "old"})
	x.sessions[sessionID(req)] = session{role: "admin", until: time.Now().Add(-time.Second)}
	if x.role(req) != "" {
		t.Fatal("expired session")
	}
}

type basicBackend struct{ *fake }

func (b basicBackend) Stats() model.Stats { return model.Stats{Mode: "basic"} }
func TestBasicOutput(t *testing.T) {
	h := New(basicBackend{&fake{}}, "")
	for _, path := range []string{"/api/search", "/api/torrents/" + id, "/api/export"} {
		w := request(h, "GET", path, "", "")
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), hash1) {
			t.Fatal(w.Body)
		}
		for _, key := range []string{"files", "content_type", "seeders", "title", "first_seen", "category", "source", "tags"} {
			if strings.Contains(w.Body.String(), "\""+key+"\"") {
				t.Fatal(key, w.Body)
			}
		}
	}
}
func TestAdvancedArgs(t *testing.T) {
	f := &fake{}
	h := New(f, "")
	if w := request(h, "GET", "/api/search?language=zh,en&genre=Drama&content_type=tv_show&season=1&episode=4&files=true&facets=true&sort=seeders&tag=ok", "", ""); w.Code != 200 || f.query.Language != "zh,en" || !f.query.Facets || !f.query.Files || f.query.Episode != 4 {
		t.Fatal(w.Body, f.query)
	}
	for _, q := range []string{"year=-1", "files=bad", "visibility=bad", "content_type=unknown", "language=foo,,"} {
		if w := request(h, "GET", "/api/search?"+q, "", ""); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
}
