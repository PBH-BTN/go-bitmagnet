package clickhouse

import (
	"context"
	"fmt"
	"magnetharvester/internal/model"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBasicClickHouse(t *testing.T) {
	c := DefaultConfig()
	c.Basic = true
	c.Address = os.Getenv("MH_TEST_CH_ADDRESS")
	if c.Address == "" {
		t.Skip("set MH_TEST_CH_ADDRESS")
	}
	c.Password = os.Getenv("MH_TEST_CH_PASSWORD")
	c.Database = fmt.Sprintf("basic_test_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	db, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer db.conn.Exec(ctx, "DROP DATABASE "+c.Database+" SYNC")
	var cols []string
	if err = db.conn.QueryRow(ctx, "SELECT arraySort(groupArray(name)) FROM system.columns WHERE database=?", c.Database).Scan(&cols); err != nil || !slices.Equal(cols, []string{"name", "scope", "total_size", "v1", "v2"}) {
		t.Fatal(err, cols)
	}
	a := model.Torrent{Name: "样本 100%_test", V1: strings.Repeat("ab", 20), Scope: "public", TotalSize: 123, FileCount: 2, Category: "book", Files: []model.File{{Path: "secret"}}}
	b := model.Torrent{Name: "hybrid", V1: strings.Repeat("cd", 20), V2: strings.Repeat("01", 32), Scope: "public", TotalSize: 321}
	d := model.Torrent{Name: "v2", V2: strings.Repeat("02", 32), Scope: "i2p", TotalSize: 50}
	for range 2 {
		if err = db.Insert(ctx, "meta", []model.Torrent{a, b, d}); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Insert(ctx, "seen", []model.Torrent{a}); err == nil {
		t.Fatal("wrote activity in basic mode")
	}
	for _, x := range []model.Torrent{a, b, d} {
		for _, id := range []string{x.V1, x.V2} {
			if id == "" {
				continue
			}
			got, e := db.Detail(ctx, x.Scope, id)
			if e != nil || got.Name != x.Name || got.TotalSize != x.TotalSize || got.FileCount != 0 || got.Category != "" || got.Files != nil || got.V1 != x.V1 || got.V2 != x.V2 {
				t.Fatal(got, e)
			}
		}
	}
	for _, q := range []model.Search{{Query: "样本"}, {Query: "%_"}, {Hashes: []string{a.V1, d.V2}}, {Query: "-hybrid", MaxSize: 200}, {MinSize: 50, MaxSize: 220}} {
		q.Facets = true
		r, e := db.Search(ctx, q)
		if e != nil || r.Total != 1 || len(r.Items) != 1 || r.Items[0].ID != a.V1 {
			t.Fatal(q, r, e)
		}
	}
	r, e := db.Search(ctx, model.Search{Limit: 1, Facets: true, Sort: "size_desc"})
	if e != nil || !r.HasMore || r.Total != 2 || len(r.Items) != 1 || r.Items[0].ID != b.V2 {
		t.Fatal(r, e)
	}
}
