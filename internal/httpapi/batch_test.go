package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"magnetharvester/internal/model"
)

type batchFixture struct {
	fake
	groups    []int
	single    int
	busyGroup int
}

func (db *batchFixture) ImportBatch(_ context.Context, rows []model.Import) error {
	db.groups = append(db.groups, len(rows))
	if len(db.groups) == db.busyGroup {
		return fmt.Errorf("queue: %w", model.ErrBusy)
	}
	for _, m := range rows {
		if m.Magnet == "magnet:?bad" {
			return errors.New("missing hash")
		}
	}
	db.rows = append(db.rows, rows...)
	return nil
}

func (db *batchFixture) Import(ctx context.Context, m model.Import) error {
	db.single++
	if m.Magnet == "magnet:?bad" {
		return errors.New("missing hash")
	}
	return db.fake.Import(ctx, m)
}

func TestGroupedImport(t *testing.T) {
	link := "magnet:?xt=urn:btih:" + hash1
	record := `{"infoHash":"` + hash1 + `","source":"local"}`
	upload := func(t *testing.T, db *batchFixture, body string, status int) receipt {
		t.Helper()
		w := request(New(db, ""), "POST", "/import?scope=i2p", body, "")
		var result receipt
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return result
	}
	t.Run("max rows and final group", func(t *testing.T) {
		db := &batchFixture{}
		r := upload(t, db, strings.Repeat(link+"\n", 512)+record, 202)
		if r.Accepted != 513 || !slices.Equal(db.groups, []int{256, 256, 1}) || db.single != 0 || db.rows[512].Hash != hash1 || db.rows[0].Scope != "i2p" {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("max bytes before next row", func(t *testing.T) {
		db := &batchFixture{}
		row := `{"infoHash":"` + hash1 + `","padding":"` + strings.Repeat("x", 700000) + `"}`
		r := upload(t, db, strings.Repeat(row+"\n", 3), 202)
		if r.Accepted != 3 || !slices.Equal(db.groups, []int{2, 1}) || db.single != 0 {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("capacity resumes on first uncommitted original line", func(t *testing.T) {
		db := &batchFixture{busyGroup: 2}
		r := upload(t, db, "bad\n\n"+strings.Repeat(link+"\n", 256)+"\n"+record+"\n"+link+"\nbad\n", 503)
		if r.Accepted != 256 || r.Rejected != 1 || r.ResumeLine != 260 || r.Errors[0].Line != 1 || db.single != 0 || !slices.Equal(db.groups, []int{256, 2}) {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("invalid group retries individually", func(t *testing.T) {
		db := &batchFixture{}
		r := upload(t, db, record+"\n\nmagnet:?bad\n"+link, 207)
		if r.Accepted != 2 || r.Rejected != 1 || r.Errors[0].Line != 3 || db.single != 3 || len(db.rows) != 2 || !slices.Equal(db.groups, []int{3}) {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("backpressure during fallback", func(t *testing.T) {
		db := &batchFixture{fake: fake{busyAt: 2}}
		r := upload(t, db, record+"\n\nmagnet:?bad\n"+link, 503)
		if r.Accepted != 1 || r.Rejected != 1 || r.ResumeLine != 4 || db.single != 3 || len(db.rows) != 1 {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("flush accepted prefix before scanner error", func(t *testing.T) {
		db := &batchFixture{}
		r := upload(t, db, link+"\n"+strings.Repeat("x", maxLine+10), 413)
		if r.Accepted != 1 || r.ResumeLine != 2 || db.single != 0 || !slices.Equal(db.groups, []int{1}) {
			t.Fatal(r, db.groups, db.single)
		}
	})
	t.Run("torrent skips batch", func(t *testing.T) {
		db := &batchFixture{}
		r := upload(t, db, `d4:infod4:name4:testee`, 202)
		if r.Accepted != 1 || db.single != 1 || len(db.groups) != 0 || len(db.rows[0].Torrent) == 0 {
			t.Fatal(r)
		}
	})
}
