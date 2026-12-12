package classifier

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"magnetharvester/internal/model"
)

type rule struct {
	NameRegex   string   `yaml:"name_regex"`
	FileRegex   string   `yaml:"file_regex"`
	Category    string   `yaml:"category"`
	MinSize     uint64   `yaml:"min_size"`
	MaxSize     uint64   `yaml:"max_size"`
	ContentType string   `yaml:"content_type"`
	Title       string   `yaml:"title"`
	Languages   []string `yaml:"languages"`
	Genres      []string `yaml:"genres"`
	Year        int      `yaml:"year"`
	TMDBID      int      `yaml:"tmdb_id"`
	IMDBID      string   `yaml:"imdb_id"`
	name, file  *regexp.Regexp
}

// Empty lists mean "clear this value", whereas an omitted list preserves it.
func (r rule) MarshalYAML() (any, error) {
	type plain rule
	var node yaml.Node
	if err := node.Encode(plain(r)); err != nil {
		return nil, err
	}
	fields := node.Content[:0]
	for i := 0; i < len(node.Content); i += 2 {
		key, val := node.Content[i], node.Content[i+1]
		if key.Value == "languages" && r.Languages == nil || key.Value == "genres" && r.Genres == nil {
			continue
		}
		if val.Kind == yaml.ScalarNode && (val.Value == "" || val.Tag == "!!int" && val.Value == "0") {
			continue
		}
		fields = append(fields, key, val)
	}
	node.Content = fields
	return &node, nil
}

func readSource(filename string) (*source, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errors.New("classifier rules exceed 1 MiB")
	}
	return decodeSource(b)
}

func decodeSource(b []byte) (*source, error) {
	var cfg source
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("classifier rules: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one classifier rules document")
	}
	if cfg.Rules == nil && cfg.Workflows == nil && cfg.Flags == nil && cfg.Keywords == nil && cfg.Extensions == nil && cfg.FlagDefinitions == nil && cfg.Actions == nil {
		return nil, errors.New("empty classifier source")
	}
	return &cfg, nil
}

var (
	langCode = regexp.MustCompile(`^[a-z]{2}$`)
	imdbID   = regexp.MustCompile(`^tt[0-9]{7,10}$`)
)

func (r *rule) compile() error {
	switch {
	case r.NameRegex == "" && r.FileRegex == "" && r.Category == "" && r.MinSize == 0 && r.MaxSize == 0:
		return errors.New("at least one condition is required")
	case r.Category != "" && !model.ValidCategory(r.Category):
		return errors.New("unknown category")
	case r.MinSize > r.MaxSize && r.MaxSize != 0:
		return errors.New("invalid size range")
	case r.ContentType != "" && !model.ValidContentType(r.ContentType):
		return errors.New("unknown content_type")
	case r.Year != 0 && (r.Year < 1800 || r.Year > 2099):
		return errors.New("year must be between 1800 and 2099")
	case r.TMDBID < 0 || r.TMDBID > 2147483647 || r.IMDBID != "" && !imdbID.MatchString(r.IMDBID):
		return errors.New("invalid tmdb_id or imdb_id")
	case len(r.Title) > 256:
		return errors.New("title template exceeds 256 bytes")
	case r.Title == "" && r.ContentType == "" && r.Languages == nil && r.Genres == nil && r.Year == 0 && r.TMDBID == 0 && r.IMDBID == "":
		return errors.New("no fields to set")
	}
	for _, s := range r.Languages {
		if !langCode.MatchString(s) {
			return errors.New("languages must be lowercase two-letter codes")
		}
	}
	for _, s := range r.Genres {
		if len(s) > 96 || strings.TrimSpace(s) == "" {
			return errors.New("invalid genre")
		}
	}
	var err error
	if r.name, err = compilePattern(r.NameRegex); err != nil {
		return fmt.Errorf("name_regex: %w", err)
	}
	r.file, err = compilePattern(r.FileRegex)
	return err
}

func compilePattern(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	if len(pattern) > 4096 {
		return nil, errors.New("regular expression exceeds 4096 bytes")
	}
	return regexp.Compile(pattern)
}

func (r *rule) apply(t model.Torrent, m *model.Media) bool {
	if r.Category != "" && r.Category != t.Category || t.TotalSize < r.MinSize || r.MaxSize != 0 && t.TotalSize > r.MaxSize {
		return false
	}
	var captures []int
	if r.name != nil {
		captures = r.name.FindStringSubmatchIndex(t.Name)
		if captures == nil {
			return false
		}
	}
	if r.file != nil && !slices.ContainsFunc(t.Files, func(f model.File) bool { return r.file.MatchString(f.Path) }) {
		return false
	}
	if r.ContentType != "" {
		m.ContentType = r.ContentType
	}
	if title := r.Title; title != "" {
		if r.name != nil {
			title = string(r.name.ExpandString(nil, title, t.Name, captures))
		}
		if title = strings.TrimSpace(title); title != "" {
			m.Title = title
		}
	}
	if r.Languages != nil {
		m.Languages = slices.Clone(r.Languages)
	}
	if r.Genres != nil {
		m.Genres = slices.Clone(r.Genres)
	}
	if r.Year != 0 {
		m.Year = r.Year
	}
	if r.TMDBID != 0 {
		m.TMDBID = r.TMDBID
	}
	if r.IMDBID != "" {
		m.IMDBID = r.IMDBID
	}
	return true
}
