package bencode

import (
	"bytes"
	"strconv"
)

// Cursor reads one previously validated bencoded subtree without allocating
// nested maps, lists or path strings. The input must remain immutable.
type Cursor struct {
	b     []byte
	Count int // immediate items in the top-level files list
}

func (c Cursor) Raw() []byte { return c.b }
func (c *Cursor) consume(b byte) bool {
	if len(c.b) == 0 || c.b[0] != b {
		return false
	}
	c.b = c.b[1:]
	return true
}
func (c *Cursor) Dict() bool { return c.consume('d') }
func (c *Cursor) List() bool { return c.consume('l') }
func (c *Cursor) End() bool  { return c.consume('e') }

func (c *Cursor) Bytes() []byte {
	if len(c.b) == 0 || c.b[0] < '0' || c.b[0] > '9' {
		return nil
	}
	p := decoder{b: c.b}
	v, err := p.str()
	if err != nil {
		return nil
	}
	c.b = p.b
	return v
}

func (c *Cursor) Int() (int64, bool) {
	if !c.consume('i') {
		return 0, false
	}
	i := bytes.IndexByte(c.b, 'e')
	if i < 1 {
		return 0, false
	}
	v, err := strconv.ParseInt(string(c.b[:i]), 10, 64)
	c.b = c.b[i+1:]
	return v, err == nil
}

// Take moves past the next value and returns a view of its original bytes.
func (c *Cursor) Take() Cursor {
	p := decoder{b: c.b, budget: 250000, strict: true}
	if _, err := p.value(0, false); err != nil {
		return Cursor{}
	}
	v := Cursor{b: c.b[:len(c.b)-len(p.b)]}
	c.b = p.b
	return v
}
