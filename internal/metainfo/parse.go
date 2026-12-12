// Package metainfo validates v1, v2 and hybrid torrents without loading any payload.
package metainfo

import (
	"bytes"
	"crypto/sha1" // BitTorrent v1 identifier
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"

	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

const (
	maxInput      = 64 << 20
	maxPath       = 4096
	maxPathsBytes = 16 << 20
)

var (
	errLayout = errors.New("invalid torrent file layout")
	errHash   = errors.New("info hash mismatch")
	errLayer  = errors.New("invalid v2 piece layer")
)

// ParseTorrent hashes the exact encoded info value, excluding outer tracker fields.
// limit controls the retained file prefix only. Counts and sizes use the whole tree.
func ParseTorrent(data []byte, limit int) (model.Torrent, error) {
	if len(data) > maxInput {
		return model.Torrent{}, errors.New("torrent exceeds parser limit")
	}
	outer, raw, err := bencode.Info(data, true)
	if err != nil {
		return model.Torrent{}, err
	}
	return parse(outer.Dict("info"), raw, nil, limit, outer, false)
}

// ParseInfo handles BEP 9. target may be nil, a 20-byte wire key or a full
// 32-byte v2 hash. The outer piece layers are not transmitted by BEP 9.
func ParseInfo(data, target []byte, limit int) (model.Torrent, error) {
	if len(data) > maxInput {
		return model.Torrent{}, errors.New("info exceeds parser limit")
	}
	info, raw, err := bencode.Info(data, false)
	if err != nil {
		return model.Torrent{}, err
	}
	return parse(info, raw, target, limit, nil, false)
}

func parse(d bencode.Dict, raw, target []byte, limit int, outer bencode.Dict, basic bool) (model.Torrent, error) {
	var empty model.Torrent
	if limit < 0 {
		return empty, errors.New("negative retained file limit")
	}
	_, v1 := d["pieces"]
	_, v2 := d["meta version"]
	version, _ := d.Int("meta version")
	if !v1 && !v2 || v2 && version != 2 {
		return empty, errors.New("unsupported torrent version")
	}
	if _, ok := d["file tree"]; ok != v2 {
		return empty, errLayout
	}
	if !v1 && (d["length"] != nil || d["files"] != nil) {
		return empty, errLayout
	}
	pl, ok := d.Int("piece length")
	if !ok || pl <= 0 || (v2 && (pl < 16384 || pl&(pl-1) != 0)) {
		return empty, errors.New("invalid piece length")
	}
	name := string(d.Bytes("name"))
	if !v2 && d["name.utf-8"] != nil {
		name = string(d.Bytes("name.utf-8"))
	}
	if !part(name) {
		return empty, errors.New("invalid torrent name")
	}
	private, ok := d.Int("private")
	if d["private"] != nil && (!ok || private < 0 || private > 1) {
		return empty, errors.New("invalid privacy flag")
	}
	id := sha256.Sum256(raw)
	t := model.Torrent{Scope: "public", ID: hex.EncodeToString(id[:]), Name: name, Private: private == 1}
	matched := len(target) == 0
	if v1 {
		h := sha1.Sum(raw)
		t.V1 = hex.EncodeToString(h[:])
		matched = matched || bytes.Equal(target, h[:])
	}
	if v2 {
		t.V2 = t.ID
		matched = matched || bytes.Equal(target, id[:20]) || bytes.Equal(target, id[:])
	}
	if !matched {
		return empty, errHash
	}
	tree := treeReader{piece: uint64(pl), wrapped: outer != nil, layers: outer.Dict("piece layers")}
	if v2 {
		if outer["piece layers"] != nil && tree.layers == nil {
			return empty, errLayer
		}
		tree.verified = make(map[string]uint64)
	}
	if basic {
		total, err := tree.basicLayout(d, name, v1, v2)
		if err != nil {
			return empty, err
		}
		t.TotalSize = total
		return t, nil
	}
	var files layout
	if v1 {
		if err := files.readV1(d, name, uint64(pl), v2); err != nil {
			return empty, err
		}
	}
	if v2 {
		if err := tree.walk(d.Dict("file tree"), ""); err != nil {
			return empty, err
		}
		if len(tree.verified) != len(tree.layers) {
			return empty, errLayer
		}
		if v1 && !slices.Equal(files.files, tree.files) {
			return empty, errors.New("hybrid layouts disagree")
		}
		files = tree.layout
	}
	if len(files.files) == 0 {
		return empty, errLayout
	}
	t.TotalSize = files.total
	t.FileCount = uint32(len(files.files))
	t.Category = model.Classify(t.Name, files.files)
	// Copy the prefix so discarded paths are not kept alive by a slice.
	t.Files = slices.Clone(files.files[:min(limit, len(files.files))])
	return t, nil
}

type layout struct {
	files     []model.File
	total     uint64
	pathBytes int
}

func part(s string) bool {
	return len(s) > 0 && len(s) <= maxPath && s != "." && s != ".." && utf8.ValidString(s) && !strings.ContainsAny(s, "/\\\x00")
}
func (l *layout) add(path string, size uint64) error {
	l.pathBytes += len(path)
	if len(path) > maxPath || l.pathBytes > maxPathsBytes || size > ^uint64(0)-l.total {
		return errLayout
	}
	l.files = append(l.files, model.File{Path: path, Size: size})
	l.total += size
	return nil
}

func (l *layout) readV1(d bencode.Dict, name string, piece uint64, hybrid bool) error {
	var span uint64
	if d["files"] == nil {
		size, ok := d.Int("length")
		if !ok || size < 0 {
			return errLayout
		}
		span = uint64(size)
		if err := l.add(name, span); err != nil {
			return err
		}
	} else {
		if d["length"] != nil {
			return errLayout
		}
		list, _ := d["files"].([]any)
		paths := make(map[string]struct{}, len(list))
		for _, item := range list {
			f, _ := item.(bencode.Dict)
			n, ok := f.Int("length")
			if !ok || n < 0 || uint64(n) > ^uint64(0)-span {
				return errLayout
			}
			size := uint64(n)
			if bytes.IndexByte(f.Bytes("attr"), 'p') >= 0 {
				if hybrid && (span%piece == 0 || size != piece-span%piece) {
					return errLayout
				}
			} else {
				if hybrid && size > 0 && span%piece != 0 {
					return errLayout
				}
				parts, _ := f["path"].([]any)
				if !hybrid && f["path.utf-8"] != nil {
					parts, _ = f["path.utf-8"].([]any)
				}
				if len(parts) == 0 || len(parts) > 64 {
					return errLayout
				}
				var b strings.Builder
				for i, raw := range parts {
					p, _ := raw.([]byte)
					if !part(string(p)) || b.Len()+len(p) > maxPath {
						return errLayout
					}
					if i > 0 {
						b.WriteByte('/')
					}
					b.Write(p)
				}
				path := b.String()
				if _, ok := paths[path]; ok {
					return errLayout
				}
				paths[path] = struct{}{}
				if err := l.add(path, size); err != nil {
					return err
				}
			}
			span += size
		}
	}
	return checkPieceCount(d, span, piece)
}

func checkPieceCount(d bencode.Dict, span, piece uint64) error {
	pieces, ok := d["pieces"].([]byte)
	if !ok || len(pieces)%20 != 0 || uint64(len(pieces)/20) != ceil(span, piece) {
		return errors.New("invalid v1 piece count")
	}
	return nil
}

func ceil(n, d uint64) uint64 {
	if n == 0 {
		return 0
	}
	return 1 + (n-1)/d
}

type treeReader struct {
	layout
	piece    uint64
	wrapped  bool
	layers   bencode.Dict
	verified map[string]uint64
}

func (r *treeReader) walk(d bencode.Dict, path string) error {
	if len(d) == 0 || len(path) > maxPath {
		return errLayout
	}
	if val, ok := d[""]; ok {
		if path == "" || len(d) != 1 {
			return errLayout
		}
		leaf, _ := val.(bencode.Dict)
		n, ok := leaf.Int("length")
		if !ok || n < 0 || bytes.IndexByte(leaf.Bytes("attr"), 'p') >= 0 {
			return errLayout
		}
		root := leaf.Bytes("pieces root")
		if err := r.checkRoot(uint64(n), root, leaf["pieces root"] != nil); err != nil {
			return err
		}
		return r.add(path, uint64(n))
	}
	// Bytewise sorted path components define the shared v1/v2 file order.
	for _, name := range slices.Sorted(maps.Keys(d)) {
		if !part(name) {
			return errLayout
		}
		child := name
		if path != "" {
			child = path + "/" + name
		}
		if err := r.walk(d.Dict(name), child); err != nil {
			return err
		}
	}
	return nil
}

func (r *treeReader) checkRoot(n uint64, root []byte, hasRoot bool) error {
	if n > 0 && len(root) != 32 || n == 0 && hasRoot {
		return errLayer
	}
	if r.wrapped && n > r.piece {
		k := string(root)
		if prev, ok := r.verified[k]; ok {
			if prev != n {
				return errLayer
			}
		} else {
			if !checkLayer(r.layers.Bytes(k), root, n, r.piece) {
				return errLayer
			}
			r.verified[k] = n
		}
	}
	return nil
}

func checkLayer(layer, root []byte, size, piece uint64) bool {
	if len(layer) == 0 || len(layer) > maxInput || len(layer)%32 != 0 || uint64(len(layer)/32) != ceil(size, piece) {
		return false
	}
	// A 64 MiB layer has at most 2^21 leaves. Precompute the padding
	// subtree at each height, then read the supplied hashes in place.
	var pads [22][32]byte
	for step := uint64(16384); step < piece; step *= 2 {
		pads[0] = pair(pads[0], pads[0])
	}
	height := bits.Len(uint(len(layer)/32 - 1))
	for i := 1; i < height; i++ {
		pads[i] = pair(pads[i-1], pads[i-1])
	}
	sum := layerRoot(layer, pads[:height+1])
	return bytes.Equal(sum[:], root)
}

func layerRoot(layer []byte, pads [][32]byte) [32]byte {
	height := len(pads) - 1
	if len(layer) == 0 {
		return pads[height]
	}
	if height == 0 {
		return [32]byte(layer)
	}
	split := min(len(layer), 32<<(height-1))
	return pair(layerRoot(layer[:split], pads[:height]), layerRoot(layer[split:], pads[:height]))
}
func pair(a, b [32]byte) [32]byte {
	var block [64]byte
	copy(block[:32], a[:])
	copy(block[32:], b[:])
	return sha256.Sum256(block[:])
}
