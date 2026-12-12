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
	b      []byte
	budget int
	strict bool
	info   []byte
}

var invalid = errors.New("invalid bencode or limit exceeded")

// Message reads one dictionary. BEP 9 data frames have a trailing binary piece.
func Message(b []byte) (Dict, []byte, error) {
	p := decoder{b: b, budget: 4096}
	v, err := p.value(0)
	d, ok := v.(Dict)
	if err != nil || !ok {
		return nil, nil, invalid
	}
	return d, p.b, nil
}

// Info returns the root dictionary for raw info, or the enclosing .torrent
// dictionary and the literal encoded info value when wrapped is true.
func Info(b []byte, wrapped bool) (Dict, []byte, error) {
	p := decoder{b: b, budget: 250000, strict: true}
	v, err := p.value(0)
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

func (p *decoder) value(depth int) (any, error) {
	p.budget--
	if len(p.b) == 0 || p.budget < 0 || depth > 64 {
		return nil, invalid
	}
	c := p.b[0]
	if c >= '0' && c <= '9' {
		return p.str()
	}
	p.b = p.b[1:]
	switch c {
	case 'i':
		i := bytes.IndexByte(p.b, 'e')
		if i <= 0 || i > 20 {
			return nil, invalid
		}
		raw := string(p.b[:i])
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != raw {
			return nil, invalid
		}
		p.b = p.b[i+1:]
		return n, nil
	case 'l', 'd':
		var d Dict
		var a []any
		if c == 'd' {
			d = make(Dict)
		}
		var prev string
		for len(p.b) > 0 {
			if p.b[0] == 'e' {
				p.b = p.b[1:]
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
				key = string(b)
				if _, exists := d[key]; exists || (p.strict && key < prev) {
					return nil, invalid
				}
				prev = key
			}
			start := p.b
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			if c == 'l' {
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
