package metainfo

import (
	"bytes"
	"errors"
	"slices"
	"unicode/utf8"

	"magnetharvester/internal/metainfo/bencode"
	"magnetharvester/internal/model"
)

// ParseBasicTorrent verifies a complete .torrent without materializing its file
// tree or classifying it. Private remains available to the admission policy.
func ParseBasicTorrent(data []byte) (model.Torrent, error) {
	if len(data) > maxInput {
		return model.Torrent{}, errors.New("torrent exceeds parser limit")
	}
	outer, raw, err := bencode.CompactInfo(data, true)
	if err != nil {
		return model.Torrent{}, err
	}
	return parse(outer.Dict("info"), raw, nil, 0, outer, true)
}

// ParseBasicInfo validates the literal BEP 9 info dictionary and target.
func ParseBasicInfo(data, target []byte) (model.Torrent, error) {
	if len(data) > maxInput {
		return model.Torrent{}, errors.New("info exceeds parser limit")
	}
	d, raw, err := bencode.CompactInfo(data, false)
	if err != nil {
		return model.Torrent{}, err
	}
	return parse(d, raw, target, 0, nil, true)
}

// A v1 path is the original encoded list of components. Its canonical
// bencoding makes byte equality equivalent to component-by-component equality.
// For v2 the sorted dictionary already guarantees unique paths.
type basicFile struct {
	path bencode.Cursor
	size uint64
}

type basicLayout struct {
	files     []basicFile
	single    string
	pathBytes int
	total     uint64
	index     int
	hybrid    bool
}

func (r *treeReader) basicLayout(d bencode.Dict, name string, v1, v2 bool) (uint64, error) {
	l := basicLayout{hybrid: v1 && v2}
	if v1 {
		if err := l.v1(d, name, r.piece); err != nil {
			return 0, err
		}
		if !v2 {
			return l.total, nil
		}
		l.total, l.pathBytes = 0, 0
	}
	tree, _ := d["file tree"].(bencode.Cursor)
	var stack [64][]byte
	if err := l.walk(r, &tree, stack[:0], 0); err != nil {
		return 0, err
	}
	if l.hybrid && l.index != len(l.files) {
		return 0, errLayout
	}
	if len(r.verified) != len(r.layers) {
		return 0, errLayer
	}
	return l.total, nil
}

func (l *basicLayout) add(pathLen int, size uint64) error {
	l.pathBytes += pathLen
	if pathLen > maxPath || l.pathBytes > maxPathsBytes || size > ^uint64(0)-l.total {
		return errLayout
	}
	l.total += size
	return nil
}

func (l *basicLayout) v1(d bencode.Dict, name string, piece uint64) error {
	if d["files"] == nil {
		size, ok := d.Int("length")
		if !ok || size < 0 {
			return errLayout
		}
		l.single = name
		l.total = uint64(size)
		if l.hybrid {
			l.files = []basicFile{{size: l.total}}
		}
		return checkPieceCount(d, l.total, piece)
	}
	items, ok := d["files"].(bencode.Cursor)
	if !ok || d["length"] != nil || !items.List() {
		return errLayout
	}
	l.files = make([]basicFile, 0, items.Count)
	var span uint64
	for !items.End() {
		f, err := readFile(&items)
		if err != nil || f.size > ^uint64(0)-span {
			return errLayout
		}
		if f.padding {
			if l.hybrid && (span%piece == 0 || f.size != piece-span%piece) {
				return errLayout
			}
		} else {
			if l.hybrid && f.size > 0 && span%piece != 0 {
				return errLayout
			}
			if !l.hybrid && f.utf8.Raw() != nil {
				f.path = f.utf8
			}
			n, ok := pathLength(f.path)
			if !ok {
				return errLayout
			}
			if err := l.add(n, f.size); err != nil {
				return err
			}
			l.files = append(l.files, basicFile{f.path, f.size})
		}
		span += f.size
	}
	if len(l.files) == 0 {
		return errLayout
	}
	if !l.hybrid {
		// In hybrids exact, ordered agreement with the v2 tree below
		// provides duplicate detection without a second sort.
		slices.SortFunc(l.files, func(a, b basicFile) int { return bytes.Compare(a.path.Raw(), b.path.Raw()) })
		for i := 1; i < len(l.files); i++ {
			if bytes.Equal(l.files[i-1].path.Raw(), l.files[i].path.Raw()) {
				return errLayout
			}
		}
	}
	return checkPieceCount(d, span, piece)
}

type fileFields struct {
	size             uint64
	padding, hasRoot bool
	root             []byte
	path, utf8       bencode.Cursor
}

func readFile(c *bencode.Cursor) (fileFields, error) {
	var f fileFields
	if !c.Dict() {
		return f, errLayout
	}
	length := false
	for !c.End() {
		key := c.Bytes()
		if key == nil {
			return f, errLayout
		}
		v := c.Take()
		switch string(key) {
		case "attr":
			f.padding = bytes.IndexByte(v.Bytes(), 'p') >= 0
		case "length":
			n, ok := v.Int()
			if !ok || n < 0 {
				return f, errLayout
			}
			f.size = uint64(n)
			length = true
		case "path":
			f.path = v
		case "path.utf-8":
			f.utf8 = v
		case "pieces root":
			f.root = v.Bytes()
			f.hasRoot = true
		}
	}
	if !length {
		return f, errLayout
	}
	return f, nil
}

func validComponent(b []byte) bool {
	return len(b) > 0 && len(b) <= maxPath && string(b) != "." && string(b) != ".." && utf8.Valid(b) && !bytes.ContainsAny(b, "/\\\x00")
}

func pathLength(c bencode.Cursor) (int, bool) {
	if !c.List() {
		return 0, false
	}
	n, parts := -1, 0
	for !c.End() {
		b := c.Bytes()
		n += 1 + len(b)
		parts++
		if !validComponent(b) || n > maxPath || parts > 64 {
			return 0, false
		}
	}
	return n, parts > 0
}

func (l *basicLayout) matches(stack [][]byte, size uint64) bool {
	if l.index >= len(l.files) || l.files[l.index].size != size {
		return false
	}
	if l.single != "" {
		return len(stack) == 1 && string(stack[0]) == l.single
	}
	p := l.files[l.index].path
	if !p.List() {
		return false
	}
	for _, name := range stack {
		if !bytes.Equal(name, p.Bytes()) {
			return false
		}
	}
	return p.End()
}

// Canonical dictionaries are already in BEP 52 path order. Only the active
// path's component slices are needed to compare a hybrid with its v1 layout.
func (l *basicLayout) walk(r *treeReader, c *bencode.Cursor, stack [][]byte, n int) error {
	if n > maxPath || !c.Dict() || c.End() {
		return errLayout
	}
	for {
		key := c.Bytes()
		if key == nil {
			return errLayout
		}
		if len(key) == 0 {
			if len(stack) == 0 {
				return errLayout
			}
			f, err := readFile(c)
			if err != nil || f.padding || !c.End() {
				return errLayout
			}
			if err := r.checkRoot(f.size, f.root, f.hasRoot); err != nil {
				return err
			}
			if l.hybrid && !l.matches(stack, f.size) {
				return errLayout
			}
			l.index++
			return l.add(n, f.size)
		}
		if !validComponent(key) || len(stack) >= 64 {
			return errLayout
		}
		length := n + len(key)
		if n != 0 {
			length++
		}
		if err := l.walk(r, c, append(stack, key), length); err != nil {
			return err
		}
		if c.End() {
			return nil
		}
	}
}
