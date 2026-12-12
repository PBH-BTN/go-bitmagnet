package bencode

import (
	"bytes"
	"strings"
	"testing"
)

func TestCompactInfoPreservesLiteralBytes(t *testing.T) {
	file := Dict{"length": 7, "path": []any{"folder", "name"}}
	info := Dict{"extra": "unused", "files": []any{file}, "name": "sample"}
	layerKey := strings.Repeat("k", 32)
	wire := Encode(Dict{"announce": "ignored", "info": info, "piece layers": Dict{layerKey: "layer"}})
	d, raw, err := CompactInfo(wire, true)
	if err != nil || !bytes.Equal(raw, Encode(info)) {
		t.Fatal(err, string(raw))
	}
	if d["announce"] != nil || d.Dict("info")["extra"] != nil || string(d.Dict("piece layers").Bytes(layerKey)) != "layer" {
		t.Fatal("unexpected outer dictionary", d)
	}
	files := d.Dict("info")["files"].(Cursor)
	if files.Count != 1 || !files.List() {
		t.Fatal("missing file list")
	}
	entry := files.Take()
	if !bytes.Equal(entry.Raw(), Encode(file)) || !files.End() || !entry.Dict() || string(entry.Bytes()) != "length" {
		t.Fatal("bad file entry")
	}
	if n, ok := entry.Int(); !ok || n != 7 {
		t.Fatal("bad integer")
	}
	if string(entry.Bytes()) != "path" || !entry.List() || string(entry.Bytes()) != "folder" || string(entry.Bytes()) != "name" || !entry.End() || !entry.End() {
		t.Fatal("bad path")
	}
}

func TestCompactInfoChecksSkippedValues(t *testing.T) {
	for _, s := range []string{
		"d5:filesld0:i1e0:i2eeee",
		"d5:filesld1:bi1e1:ai2eeee",
		"d5:filesli+1eee",
		"d5:filesli-0eee",
		"d5:filesli00eee",
		"d5:filesli9223372036854775808eee",
		"d6:unusedl01:xee",
		"d6:unusedl" + strings.Repeat("0:", 250000) + "ee",
		"d6:unused" + strings.Repeat("l", 65) + strings.Repeat("e", 66),
	} {
		if _, _, err := CompactInfo([]byte(s), false); err == nil {
			t.Errorf("invalid skipped bencode accepted: %.60s", s)
		}
	}
}

func TestMessageAllowsUnsortedKeysButNotDuplicates(t *testing.T) {
	d, tail, err := Message([]byte("d1:zi1e1:ai2eeBODY"))
	if err != nil || d["a"] != int64(2) || string(tail) != "BODY" {
		t.Fatal(d, string(tail), err)
	}
	if _, _, err := Message([]byte("d1:zi1e1:zi2ee")); err == nil {
		t.Fatal("duplicate key")
	}
}
