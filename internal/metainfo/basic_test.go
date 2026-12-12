package metainfo

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

func fixture(kind string, count int) dict {
	d := dict{"name": "demo", "private": 1, "piece length": 16384}
	files := make([]any, 0, count)
	tree := dict{}
	root := make([]byte, 32)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("episode_%05d.1080p.x264-group.mkv", i)
		files = append(files, dict{"length": 16384, "path": []any{"series", name}})
		tree[name] = dict{"": dict{"length": 16384, "pieces root": root}}
	}
	if kind != "v2" {
		d["files"] = files
		d["pieces"] = make([]byte, count*20)
	}
	if kind != "v1" {
		d["meta version"] = 2
		d["file tree"] = dict{"series": tree}
	}
	return d
}

func compareBasic(t *testing.T, full model.Torrent, fullErr error, compact model.Torrent, basicErr error) {
	t.Helper()
	if (fullErr != nil) != (basicErr != nil) {
		t.Fatalf("different validation: full %v, basic %v", fullErr, basicErr)
	}
	if fullErr != nil {
		return
	}
	if full.Basic() != compact.Basic() || full.Private != compact.Private || full.ID != compact.ID || compact.Files != nil || compact.FileCount != 0 || compact.Category != "" {
		t.Fatalf("full %+v vs basic %+v", full, compact)
	}
}

func compareTorrent(t *testing.T, raw []byte) {
	t.Helper()
	a, err := ParseTorrent(raw, 0)
	b, err2 := ParseBasicTorrent(raw)
	compareBasic(t, a, err, b, err2)
}

func compareInfo(t *testing.T, raw, target []byte) {
	t.Helper()
	a, err := ParseInfo(raw, target, 0)
	b, err2 := ParseBasicInfo(raw, target)
	compareBasic(t, a, err, b, err2)
}

func TestBasicMatchesThresholdZero(t *testing.T) {
	for _, kind := range []string{"v1", "v2", "hybrid"} {
		t.Run(kind, func(t *testing.T) {
			d := fixture(kind, 10)
			raw := bencode.Encode(d)
			h1, h2 := sha1.Sum(raw), sha256.Sum256(raw)
			for _, key := range [][]byte{nil, h1[:], h2[:20], h2[:], {1, 2, 3}} {
				compareInfo(t, raw, key)
			}
			outer := bencode.Encode(dict{"info": d, "announce": "ignored", "extra": d})
			compareTorrent(t, outer)
			got, err := ParseBasicTorrent(outer)
			if err != nil || !got.Private || got.TotalSize != 163840 || got.Name != "demo" {
				t.Fatal(got, err)
			}
			full, err := ParseTorrent(outer, 0)
			if err != nil || full.Category != "video" || full.FileCount != 10 || len(full.Files) != 0 {
				t.Fatalf("full threshold zero changed: %+v %v", full, err)
			}
			clear(outer)
			if got.Name != "demo" {
				t.Error("name aliases input")
			}
			h2[31] ^= 1
			if _, err := ParseBasicInfo(raw, h2[:]); !errors.Is(err, errHash) {
				t.Fatal(err)
			}
		})
	}
}

func TestBasicMalformedInputs(t *testing.T) {
	for _, mutate := range []func(dict){
		func(d dict) { d["files"] = 123 },
		func(d dict) { d["files"] = []any{} },
		func(d dict) { d["files"].([]any)[1] = d["files"].([]any)[0] },
		func(d dict) { d["files"].([]any)[0].(dict)["length"] = -1 },
		func(d dict) { d["files"].([]any)[0].(dict)["path"] = []any{""} },
		func(d dict) { d["files"].([]any)[0].(dict)["path"] = []any{1} },
		func(d dict) { d["files"].([]any)[0].(dict)["path"] = []any{"a/b"} },
		func(d dict) { d["files"].([]any)[0].(dict)["path"] = []any{strings.Repeat("a", 4096), "b"} },
		func(d dict) { d["files"].([]any)[0].(dict)["path"] = []any{".."} },
		func(d dict) { d["pieces"] = "" },
		func(d dict) { d["private"] = 2 },
		func(d dict) { d["length"] = 9 },
		func(d dict) { d["name"] = "." },
		func(d dict) { d["piece length"] = 0 },
	} {
		for _, kind := range []string{"v1", "hybrid"} {
			d := fixture(kind, 2)
			mutate(d)
			raw := bencode.Encode(d)
			compareInfo(t, raw, nil)
			if _, err := ParseBasicInfo(raw, nil); err == nil {
				t.Fatalf("accepted malformed %v", d)
			}
		}
	}
	for _, tree := range []any{
		123, dict{}, dict{"x": dict{}}, dict{"x": dict{"": dict{"length": -1}}},
		dict{"x": dict{"": dict{"length": 0, "pieces root": ""}}},
		dict{"": dict{"length": 0}}, dict{"x": dict{"": dict{"length": 1}}},
		dict{"x": dict{"": dict{"length": 0}, "y": dict{"": dict{"length": 0}}}},
	} {
		d := fixture("v2", 1)
		d["file tree"] = tree
		raw := bencode.Encode(d)
		compareInfo(t, raw, nil)
		if _, err := ParseBasicInfo(raw, nil); err == nil {
			t.Fatalf("accepted %v", tree)
		}
	}
	d := fixture("hybrid", 2)
	slices.Reverse(d["files"].([]any))
	if _, err := ParseBasicInfo(bencode.Encode(d), nil); err == nil {
		t.Fatal("hybrid reordered paths accepted")
	}
}

func TestBasicUTF8AndDuplicatePaths(t *testing.T) {
	d := fixture("v1", 2)
	items := d["files"].([]any)
	d["name.utf-8"] = "剧集"
	items[0].(dict)["path.utf-8"] = []any{"剧集", "第一集.mkv"}
	items[1].(dict)["path.utf-8"] = []any{"剧集", "第二集.mkv"}
	if got, err := ParseBasicInfo(bencode.Encode(d), nil); err != nil || got.Name != "剧集" {
		t.Fatal(got, err)
	}
	items[1].(dict)["path.utf-8"] = items[0].(dict)["path.utf-8"]
	if _, err := ParseBasicInfo(bencode.Encode(d), nil); err == nil {
		t.Fatal("duplicate UTF-8 path accepted")
	}
}

func TestBasicSingleAndPieceLayers(t *testing.T) {
	d := v1Torrent()
	d["meta version"] = 2
	d["file tree"] = dict{"demo": dict{"": dict{"length": 1024, "pieces root": make([]byte, 32)}}}
	compareInfo(t, bencode.Encode(d), nil)
	if _, err := ParseBasicInfo(bencode.Encode(d), nil); err != nil {
		t.Fatal(err)
	}
	nodes := bytes.Repeat([]byte{42}, 64)
	root := sha256.Sum256(nodes)
	d = dict{"name": "demo", "meta version": 2, "piece length": 16384, "file tree": dict{"demo": dict{"": dict{"length": 32768, "pieces root": root[:]}}}}
	outer := dict{"info": d, "piece layers": dict{string(root[:]): nodes}}
	raw := bencode.Encode(outer)
	compareTorrent(t, raw)
	if _, err := ParseBasicTorrent(raw); err != nil {
		t.Fatal(err)
	}
	nodes[0] ^= 1
	if _, err := ParseBasicTorrent(bencode.Encode(outer)); !errors.Is(err, errLayer) {
		t.Fatal(err)
	}
}

func BenchmarkParseInfo(b *testing.B) {
	for _, kind := range []string{"v1", "v2", "hybrid"} {
		raw := bencode.Encode(fixture(kind, 10000))
		for _, mode := range []string{"full-limit-zero", "basic"} {
			b.Run(kind+"/"+mode, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(raw)))
				for b.Loop() {
					var got model.Torrent
					var err error
					if mode == "basic" {
						got, err = ParseBasicInfo(raw, nil)
					} else {
						got, err = ParseInfo(raw, nil, 0)
					}
					if err != nil || got.TotalSize != 163840000 {
						b.Fatal(err, got.TotalSize)
					}
				}
			})
		}
	}
}

func TestLayerRootAgainstPaddedTree(t *testing.T) {
	for _, piece := range []uint64{16384, 32768, 1048576} {
		for n := 1; n <= 65; n++ {
			width := 1
			for width < n {
				width *= 2
			}
			leaves := make([][32]byte, width)
			var pad [32]byte
			for size := uint64(16384); size < piece; size *= 2 {
				pad = pair(pad, pad)
			}
			var raw []byte
			for i := range leaves {
				leaves[i] = pad
				if i < n {
					leaves[i][0] = byte(i + 1)
					raw = append(raw, leaves[i][:]...)
				}
			}
			for len(leaves) > 1 {
				for i := 0; i < len(leaves); i += 2 {
					leaves[i/2] = pair(leaves[i], leaves[i+1])
				}
				leaves = leaves[:len(leaves)/2]
			}
			if !checkLayer(raw, leaves[0][:], uint64(n)*piece, piece) {
				t.Fatalf("%d pieces of %d bytes", n, piece)
			}
		}
	}
}
