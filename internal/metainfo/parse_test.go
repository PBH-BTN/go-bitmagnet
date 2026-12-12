package metainfo

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"magnetharvester/internal/metainfo/bencode"
)

type dict = bencode.Dict

func v1Torrent() dict {
	return dict{"name": "demo", "length": 1024, "piece length": 16384, "pieces": make([]byte, 20), "private": 1}
}

func TestV1Identity(t *testing.T) {
	v1 := v1Torrent()
	raw := bencode.Encode(v1)
	sum := sha1.Sum(raw)
	id := sha256.Sum256(raw)
	got, err := ParseTorrent(bencode.Encode(dict{"announce": "ignored", "info": v1}), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != hex.EncodeToString(id[:]) || got.V1 != hex.EncodeToString(sum[:]) || got.V2 != "" ||
		!got.Private || got.Name != "demo" || got.FileCount != 1 || got.TotalSize != 1024 || len(got.Files) != 1 || got.Files[0].Size != 1024 {
		t.Fatalf("%+v", got)
	}
	for _, key := range [][]byte{sum[:19], id[:], id[:20]} {
		if _, err := ParseInfo(raw, key, 1); !errors.Is(err, errHash) {
			t.Fatal("unexpected hash acceptance", err)
		}
	}
}

func TestHybridPaddingAndTruncation(t *testing.T) {
	root := make([]byte, 32)
	hybrid := dict{
		"meta version": 2, "name": "folder", "piece length": 16384,
		"file tree": dict{
			"a": dict{"": dict{"length": 10, "pieces root": root}},
			"z": dict{"b": dict{"": dict{"length": 9, "pieces root": root}}},
		},
		"files": []any{
			dict{"length": 10, "path": []any{"a"}},
			dict{"length": 16374, "path": []any{".pad", "16374"}, "attr": "p"},
			dict{"length": 9, "path": []any{"z", "b"}},
		},
		"pieces": make([]byte, 40),
	}
	raw := bencode.Encode(hybrid)
	compareInfo(t, raw, nil)
	h1 := sha1.Sum(raw)
	h2 := sha256.Sum256(raw)
	for _, key := range [][]byte{h1[:], h2[:20], h2[:]} {
		got, err := ParseInfo(raw, key, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.V1 != hex.EncodeToString(h1[:]) || got.V2 != got.ID || got.TotalSize != 19 || got.FileCount != 2 ||
			len(got.Files) != 1 || got.Files[0].Path != "a" {
			t.Fatalf("%+v", got)
		}
	}
	hybrid["files"].([]any)[2].(dict)["length"] = 8
	if _, err := ParseInfo(bencode.Encode(hybrid), nil, 2); err == nil {
		t.Fatal("inconsistent layouts accepted")
	}
}

func TestV2Layer(t *testing.T) {
	// Three pieces of 32 KiB. The fourth subtree hashes a pair of zero leaves.
	nodes := bytes.Repeat([]byte("a"), 3*32)
	pad := sha256.Sum256(make([]byte, 64))
	left := sha256.Sum256(nodes[:64])
	right := sha256.Sum256(append(nodes[64:], pad[:]...))
	root := sha256.Sum256(append(left[:], right[:]...))
	v2 := dict{"name": "sample", "meta version": 2, "piece length": 32768, "file tree": dict{"sample": dict{"": dict{"length": 65537, "pieces root": root[:]}}}}
	torrent := dict{"info": v2, "piece layers": dict{string(root[:]): nodes}}
	got, err := ParseTorrent(bencode.Encode(torrent), 1)
	if err != nil || got.TotalSize != 65537 || got.V2 != got.ID || got.V1 != "" {
		t.Fatal(got, err)
	}
	nodes[0] ^= 1
	if _, err = ParseTorrent(bencode.Encode(torrent), 1); !errors.Is(err, errLayer) {
		t.Fatal("bad layer accepted", err)
	}
	delete(torrent, "piece layers")
	if _, err = ParseTorrent(bencode.Encode(torrent), 1); !errors.Is(err, errLayer) {
		t.Fatal("missing layer accepted", err)
	}
	if _, err = ParseInfo(bencode.Encode(v2), nil, 1); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, raw := range []string{
		"d1:a1:b1:a1:ce", "d1:b1:c1:a1:de", "d4:infod1:ai-0eee", "d4:infod1:ai01eee",
		strings.Repeat("d1:x", 70) + strings.Repeat("e", 70), "d9:name.utf-89999999999:ae",
	} {
		if _, _, err := bencode.Info([]byte(raw), true); err == nil {
			t.Errorf("malformed bencode accepted: %s", raw)
		}
	}
	for key, val := range (dict{"name": "..", "length": -1, "pieces": "short", "private": 2, "files": []any{}, "meta version": 3}) {
		d := v1Torrent()
		d[key] = val
		if _, err := ParseInfo(bencode.Encode(d), nil, 100); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(bencode.Encode(v1Torrent()))
	f.Add(bencode.Encode(dict{"info": v1Torrent()}))
	for _, kind := range []string{"v1", "v2", "hybrid"} {
		f.Add(bencode.Encode(fixture(kind, 2)))
		f.Add(bencode.Encode(dict{"info": fixture(kind, 2)}))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		compareInfo(t, b, nil)
		compareTorrent(t, b)
	})
}
