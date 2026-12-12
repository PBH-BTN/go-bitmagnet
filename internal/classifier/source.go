package classifier

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"cel.dev/cel-go/cel"
	"go.yaml.in/yaml/v3"
)

// The original BitMagnet workflow and metadata groups, from e31b30d.
// Copyright 2023 bitmagnet contributors, MIT, see bitmagnet.LICENSE.
//
//go:embed bitmagnet.yml
var upstreamYAML []byte

// Schema for BitMagnet 0.1 workflow files (same license as bitmagnet.yml).
//
//go:embed bitmagnet.schema.json
var WorkflowSchema string

type source struct {
	Schema          string              `yaml:"$schema,omitempty"`
	Workflow        string              `yaml:"workflow,omitempty"`
	Workflows       map[string]any      `yaml:"workflows"`
	Actions         map[string]any      `yaml:"actions,omitempty"`
	FlagDefinitions map[string]string   `yaml:"flag_definitions"`
	Flags           map[string]any      `yaml:"flags"`
	Keywords        map[string][]string `yaml:"keywords"`
	Extensions      map[string][]string `yaml:"extensions"`
	Rules           []rule              `yaml:"rules,omitempty"`
}

// An exported document already contains the built-in groups. Do not treat
// those defaults as newly configured filters when reading that document.
func mergeGroup(current, incoming []string) []string {
	if len(incoming) >= len(current) && slices.Equal(current, incoming[:len(current)]) {
		incoming = incoming[len(current):]
	}
	return append(current, incoming...)
}

func (s *source) merge(other *source) error {
	for key, tp := range other.FlagDefinitions {
		if old, ok := s.FlagDefinitions[key]; ok && old != tp {
			return fmt.Errorf("conflicting flag definition %q", key)
		}
		s.FlagDefinitions[key] = tp
	}
	maps.Copy(s.Flags, other.Flags)
	maps.Copy(s.Workflows, other.Workflows)
	maps.Copy(s.Actions, other.Actions)
	for name, values := range other.Keywords {
		s.Keywords[name] = mergeGroup(s.Keywords[name], values)
	}
	for name, values := range other.Extensions {
		s.Extensions[name] = mergeGroup(s.Extensions[name], values)
	}
	s.Rules = append(s.Rules, other.Rules...)
	if other.Workflow != "" {
		s.Workflow = other.Workflow
	}
	return nil
}

type workflowProgram struct {
	source             *source
	workflows, actions map[string]action
	customKeywords     map[string]*regexp.Regexp
	customExtensions   map[string][]string
}

type compiler struct {
	p       *workflowProgram
	env     *cel.Env
	edges   map[string][]string
	current string
	nodes   int
}

var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,95}$`)
var workflowName = regexp.MustCompile(`^[\p{L}\p{N}_.-]{1,96}$`)

func compileWorkflows(o Options) (*workflowProgram, error) {
	s, err := decodeSource(upstreamYAML)
	if err != nil {
		return nil, err
	}
	s.Workflows["bitmagnet"] = s.Workflows["default"]
	s.Workflows["default"] = []any{"classify", "apply_filters", "auto_match"}
	s.Actions = map[string]any{}
	s.Workflow = "default"
	s.Schema = "" // The merged source may contain local actions beyond the upstream schema.
	originalKeywords := maps.Clone(s.Keywords)
	originalExtensions := maps.Clone(s.Extensions)
	files := slices.Clone(o.WorkflowFiles)
	if o.RulesFile != "" {
		files = append(files, o.RulesFile)
	}
	if len(files) > 16 {
		return nil, errors.New("at most 16 classifier sources")
	}
	for _, file := range files {
		src, err := readSource(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if err := s.merge(src); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
	if err := s.merge(&source{Workflow: o.Workflow, Flags: o.Flags, Keywords: o.Keywords, Extensions: o.Extensions}); err != nil {
		return nil, err
	}
	if o.DeleteXXX {
		s.Flags["delete_xxx"] = true
	}
	if len(s.Rules) > 256 {
		return nil, errors.New("at most 256 classifier rules")
	}
	for i := range s.Rules {
		if err := s.Rules[i].compile(); err != nil {
			return nil, fmt.Errorf("classifier rule %d: %w", i+1, err)
		}
	}
	if len(s.Workflows)+len(s.Actions) > 256 || len(s.FlagDefinitions)+len(s.Extensions)+len(s.Keywords) > 512 {
		return nil, errors.New("too many classifier definitions")
	}
	p := &workflowProgram{source: s, workflows: map[string]action{}, actions: map[string]action{}, customKeywords: map[string]*regexp.Regexp{}, customExtensions: map[string][]string{}}
	for name := range s.Actions {
		if literals[name] != nil {
			return nil, fmt.Errorf("cannot override built-in action %q", name)
		}
	}
	for group, items := range s.Keywords {
		if extra := items[len(originalKeywords[group]):]; len(extra) > 0 {
			r, err := keywordPattern(extra)
			if err != nil {
				return nil, fmt.Errorf("keywords.%s: %w", group, err)
			}
			p.customKeywords[group] = r
		}
	}
	for group, items := range s.Extensions {
		for i, ext := range items {
			ext = strings.ToLower(strings.TrimPrefix(ext, "."))
			if len(ext) == 0 || len(ext) > 64 || strings.ContainsAny(ext, "/\\\x00 \n\t") {
				return nil, fmt.Errorf("invalid extension in %s", group)
			}
			items[i] = ext
		}
		if extra := items[len(originalExtensions[group]):]; len(extra) > 0 {
			p.customExtensions[group] = extra
		}
	}
	env, err := newEnvironment(s)
	if err != nil {
		return nil, err
	}
	c := compiler{p: p, env: env, edges: map[string][]string{}}
	for _, defs := range []struct {
		kind     string
		raw      map[string]any
		compiled map[string]action
	}{
		{"actions", s.Actions, p.actions}, {"workflows", s.Workflows, p.workflows},
	} {
		for _, name := range slices.Sorted(maps.Keys(defs.raw)) {
			if !workflowName.MatchString(name) {
				return nil, fmt.Errorf("invalid %s name %q", defs.kind, name)
			}
			c.current = defs.kind + "." + name
			a, err := c.compileAction(defs.raw[name], 0)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.current, err)
			}
			defs.compiled[name] = a
		}
	}
	if p.workflows[s.Workflow] == nil {
		return nil, fmt.Errorf("unknown classifier workflow %q", s.Workflow)
	}
	if err := c.validateReferences(); err != nil {
		return nil, err
	}
	return p, nil
}

func (c *compiler) validateReferences() error {
	state := map[string]int{}
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return fmt.Errorf("recursive classifier call at %s", name)
		}
		state[name] = 1
		for _, next := range c.edges[name] {
			if err := visit(next); err != nil {
				return err
			}
		}
		state[name] = 2
		return nil
	}
	for name := range c.edges {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}

// SourceYAML returns the merged classifier document. No HTTP or database
// credentials are part of this source.
func (e *Engine) SourceYAML() ([]byte, error) { return yaml.Marshal(e.program.source) }

func (e *Engine) ValidateWorkflow(name string) error {
	if name == "" || name == "default" || e.program != nil && e.program.workflows[name] != nil {
		return nil
	}
	return fmt.Errorf("unknown classifier workflow %q", name)
}

// BitMagnet keywords match delimited words. A backslash preserves the exact
// case of a letter and '*' consumes only letters or digits, not separators.
func keywordPattern(words []string) (*regexp.Regexp, error) {
	if len(words) == 0 || len(words) > 4096 {
		return nil, errors.New("expected 1 to 4096 keywords")
	}
	var expr strings.Builder
	expr.WriteString(`(?i)(?:^|[^\pL\pN])(?:`)
	for i, word := range words {
		if word == "" || len(word) > 256 {
			return nil, errors.New("invalid keyword length")
		}
		if i != 0 {
			expr.WriteByte('|')
		}
		escaped := false
		level := 0
		for _, ch := range word {
			if escaped {
				expr.WriteString("(?-i:" + regexp.QuoteMeta(string(ch)) + ")")
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case '(':
				level++
				if level > 1 {
					return nil, errors.New("nested keyword groups are invalid")
				}
				expr.WriteString("(?:")
			case ')':
				level--
				if level < 0 {
					return nil, errors.New("unbalanced keyword group")
				}
				expr.WriteRune(ch)
			case '|', '?', '+':
				expr.WriteRune(ch)
			case '*':
				expr.WriteString(`[\pL\pN]*`)
			case '#':
				expr.WriteString(`[0-9]`)
			case ' ':
				expr.WriteString(`[^\pL\pN]`)
			default:
				if unicode.IsUpper(ch) {
					return nil, fmt.Errorf("uppercase keyword character %q must be escaped", ch)
				}
				expr.WriteString(regexp.QuoteMeta(string(ch)))
			}
		}
		if escaped || level != 0 {
			return nil, fmt.Errorf("invalid keyword %q", word)
		}
		if expr.Len() > 64<<10 {
			return nil, errors.New("keyword group too large")
		}
	}
	expr.WriteString(`)(?:$|[^\pL\pN])`)
	return regexp.Compile(expr.String())
}
