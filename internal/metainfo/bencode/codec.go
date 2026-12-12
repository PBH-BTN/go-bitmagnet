// Package bencode decodes bounded BitTorrent messages and preserves the exact
// bytes of the info dictionary. Byte strings reference the input buffer.
package bencode

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strconv"
)

type Dict map[string]any

func (d Dict) Bytes(k string) []byte      { b, _ := d[k].([]byte); return b }
func (d Dict) Dict(k string) Dict         { x, _ := d[k].(Dict); return x }
func (d Dict) Int(k string) (int64, bool) { x, ok := d[k].(int64); return x, ok }

type decoder struct {
	b         []byte
	budget    int
	strict    bool
	info      []byte
	compact   bool
	infoDepth int
	inInfo    bool
	listCount int
}

var invalid = errors.New("invalid bencode or limit exceeded")

// Message reads one dictionary. BEP 9 data frames have a trailing binary piece.
func Message(b []byte) (Dict, []byte, error) {
	p := decoder{b: b, budget: 4096}
	v, err := p.value(0, true)
	d, ok := v.(Dict)
	if err != nil || !ok {
		return nil, nil, invalid
	}
	return d, p.b, nil
}

// Info returns the root dictionary for raw info, or the enclosing .torrent
// dictionary and the literal encoded info value when wrapped is true.
func Info(b []byte, wrapped bool) (Dict, []byte, error) {
	return info(b, wrapped, false)
}

// CompactInfo validates the same strict bencode as Info but returns Cursors
// for files and file tree. Unused torrent fields are validated and skipped.
func CompactInfo(b []byte, wrapped bool) (Dict, []byte, error) {
	return info(b, wrapped, true)
}

func info(b []byte, wrapped, compact bool) (Dict, []byte, error) {
	p := decoder{b: b, budget: 250000, strict: true, compact: compact}
	if wrapped {
		p.infoDepth = 1
	} else {
		p.inInfo = true
	}
	v, err := p.value(0, true)
	d, ok := v.(Dict)
	if err != nil || !ok || len(p.b) != 0 {
		return nil, nil, invalid
	}
	if !wrapped {
		return d, b, nil
	}
	if d.Dict("info") == nil {
		return nil, nil, errors.New("missing info dictionary")
	}
	return d, p.info, nil
}

func (p *decoder) value(depth int, keep bool) (any, error) {
	p.budget--
	if len(p.b) == 0 || p.budget < 0 || depth > 64 {
		return nil, invalid
	}
	c := p.b[0]
	if c >= '0' && c <= '9' {
		b, err := p.str()
		if !keep {
			return nil, err
		}
		return b, err
	}
	p.b = p.b[1:]
	switch c {
	case 'i':
		i := bytes.IndexByte(p.b, 'e')
		if i <= 0 || i > 20 {
			return nil, invalid
		}
		raw := p.b[:i]
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || raw[0] == '+' || i > 1 && (raw[0] == '0' || raw[0] == '-' && raw[1] == '0') {
			return nil, invalid
		}
		p.b = p.b[i+1:]
		if !keep {
			return nil, nil
		}
		return n, nil
	case 'l', 'd':
		var d Dict
		var a []any
		if keep && c == 'd' {
			d = make(Dict)
		}
		var prev []byte
		count := 0
		for len(p.b) > 0 {
			if p.b[0] == 'e' {
				p.b = p.b[1:]
				if !keep {
					if p.compact && depth == p.infoDepth+1 && c == 'l' {
						p.listCount = count
					}
					return nil, nil
				}
				if c == 'd' {
					return d, nil
				}
				return a, nil
			}
			var key string
			if c == 'd' {
				b, err := p.str()
				if err != nil || len(b) > 4096 {
					return nil, invalid
				}
				if p.strict && prev != nil && bytes.Compare(b, prev) <= 0 {
					return nil, invalid
				}
				prev = b
				if keep {
					key = string(b)
					if _, exists := d[key]; exists {
						return nil, invalid
					}
				}
			}
			start := p.b
			count++
			save, view := keep, false
			if keep && p.compact && c == 'd' {
				if depth == 0 && p.infoDepth == 1 {
					save = key == "info" || key == "piece layers"
					p.inInfo = key == "info"
				} else if depth == p.infoDepth && p.inInfo {
					switch key {
					case "file tree", "files":
						save, view = false, true
						p.listCount = 0
					case "pieces", "length", "piece length", "name", "name.utf-8", "private", "meta version":
					default:
						save = false
					}
				}
			}
			v, err := p.value(depth+1, save)
			if err != nil {
				return nil, err
			}
			if view {
				d[key] = Cursor{b: start[:len(start)-len(p.b)], Count: p.listCount}
			} else if !save {
				continue
			} else if c == 'l' {
				a = append(a, v)
			} else {
				d[key] = v
				if depth == 0 && key == "info" {
					p.info = start[:len(start)-len(p.b)]
				}
			}
		}
	}
	return nil, invalid
}

func (p *decoder) str() ([]byte, error) {
	i := bytes.IndexByte(p.b, ':')
	if i <= 0 || i > 10 || (i > 1 && p.b[0] == '0') {
		return nil, invalid
	}
	size, err := strconv.ParseUint(string(p.b[:i]), 10, 32)
	p.b = p.b[i+1:]
	if err != nil || size > uint64(len(p.b)) {
		return nil, invalid
	}
	val := p.b[:size]
	p.b = p.b[size:]
	return val, nil
}

// Encode is for the fixed set of local RPC/handshake message types.
func Encode(d Dict) []byte { return appendValue(nil, d) }
func appendValue(dst []byte, v any) []byte {
	switch x := v.(type) {
	case string:
		return appendValue(dst, []byte(x))
	case []byte:
		dst = strconv.AppendInt(dst, int64(len(x)), 10)
		return append(append(dst, ':'), x...)
	case int:
		return append(strconv.AppendInt(append(dst, 'i'), int64(x), 10), 'e')
	case Dict:
		dst = append(dst, 'd')
		for _, k := range slices.Sorted(maps.Keys(x)) {
			dst = appendValue(dst, k)
			dst = appendValue(dst, x[k])
		}
	case []any:
		dst = append(dst, 'l')
		for _, val := range x {
			dst = appendValue(dst, val)
		}
	default:
		panic("unexpected local bencode type")
	}
	return append(dst, 'e')
}
