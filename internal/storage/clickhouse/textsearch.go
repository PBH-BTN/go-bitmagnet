package clickhouse

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

type term struct{ op, text string }
type expression struct {
	sql  string
	args []any
}
type parser struct {
	tokens []term
	fields []string
	files  bool
}

// Only fixed expressions and operators enter the SQL. User values, including
// regular expressions generated from quoted text, remain query arguments.
func (p *predicates) text(q string, basic, files bool) error {
	s := parser{fields: []string{"name"}, files: files}
	if !basic {
		s.fields = append(s.fields, "media.title")
	}
	for rest := strings.TrimSpace(q); len(rest) > 0; rest = strings.TrimSpace(rest) {
		var t term
		switch rest[0] {
		case '(', ')', '|', '!':
			t.op, rest = rest[:1], rest[1:]
		case '-':
			if len(rest) > 1 {
				t.op = "!"
				rest = rest[1:]
			} else {
				t.text = "-"
				rest = ""
			}
		case '"':
			t.op = "phrase"
			t.text, rest, _ = strings.Cut(rest[1:], "\"")
		default:
			n := strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("()|!\"", r) })
			if n < 0 {
				n = len(rest)
			}
			t.text, rest = rest[:n], rest[n:]
			if t.text == "." {
				t.op = "."
			}
		}
		s.tokens = append(s.tokens, t)
		if len(s.tokens) > 96 {
			return errors.New("too many search terms")
		}
	}
	e := s.parse(0)
	if e.sql == "" {
		e = s.match(q, false)
	}
	p.add("("+e.sql+")", e.args...)
	return nil
}
func (s *parser) peek() string {
	if len(s.tokens) == 0 {
		return "end"
	}
	return s.tokens[0].op
}
func (s *parser) pop() term { v := s.tokens[0]; s.tokens = s.tokens[1:]; return v }
func combine(x, y expression, op string) expression {
	if x.sql == "" {
		return y
	}
	if y.sql == "" {
		return x
	}
	return expression{"(" + x.sql + op + y.sql + ")", append(x.args, y.args...)}
}
func (s *parser) parse(depth int) expression {
	var all, part expression
	neg := false
	for len(s.tokens) > 0 {
		t := s.pop()
		var e expression
		switch t.op {
		case ")":
			if depth > 0 {
				return combine(all, part, " OR ")
			}
			continue
		case "|":
			all = combine(all, part, " OR ")
			part = expression{}
			neg = false
			continue
		case "!":
			neg = !neg
			continue
		case "(":
			e = s.parse(depth + 1)
		case ".":
			continue
		default:
			if t.text == "" {
				continue
			}
			phrase := t.op == "phrase"
			for len(s.tokens) >= 2 && s.peek() == "." && s.tokens[1].text != "" {
				s.pop()
				t.text += " " + s.pop().text
				phrase = true
			}
			e = s.match(t.text, phrase)
		}
		if neg && e.sql != "" {
			e.sql = "NOT (" + e.sql + ")"
		}
		neg = false
		part = combine(part, e, " AND ")
	}
	return combine(all, part, " OR ")
}
func (s *parser) match(value string, phrase bool) expression {
	prefix := len(value) > 1 && strings.HasSuffix(value, "*")
	if prefix {
		value = strings.TrimSuffix(value, "*")
	}
	var pattern string
	if phrase || prefix {
		words := strings.FieldsFunc(value, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
		for i := range words {
			words[i] = regexp.QuoteMeta(words[i])
		}
		pattern = strings.Join(words, `[^\pL\pN]+`)
		if prefix && pattern != "" {
			pattern = `(?:^|[^\pL\pN])` + pattern
		}
	}
	test := func(field string) expression {
		if pattern != "" {
			return expression{"match(normalizeUTF8NFKC(" + field + "),?)", []any{"(?i)" + pattern}}
		}
		escaped := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(value) + "%"
		norm := "lowerUTF8(normalizeUTF8NFKC(" + field + "))"
		if field == "name" && !s.files {
			norm = "name_query"
		}
		return expression{norm + " LIKE lowerUTF8(normalizeUTF8NFKC(?))", []any{escaped}}
	}
	var e expression
	for _, f := range s.fields {
		if len(s.fields) == 1 && f == "name" && pattern == "" {
			v := test(f)
			v.sql = strings.Replace(v.sql, "name_query", "lowerUTF8(normalizeUTF8NFKC(name))", 1)
			e = combine(e, v, " OR ")
		} else {
			e = combine(e, test(f), " OR ")
		}
	}
	if s.files {
		f := test("x")
		f.sql = "arrayExists(x -> " + f.sql + ",paths)"
		e = combine(e, f, " OR ")
	}
	return e
}
