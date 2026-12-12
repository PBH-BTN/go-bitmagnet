package classifier

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

// Decision contains the complete desired media and tags. Delete stops the
// workflow immediately. Enrich schedules a request; Evaluate never dials.
type Decision struct {
	Media  model.Media `json:"media"`
	Tags   []string    `json:"tags"`
	Delete bool        `json:"delete"`
	Enrich bool        `json:"enrich"`
}

type execution struct {
	Decision
	ctx         context.Context
	e           *Engine
	t           model.Torrent
	flags, vars map[string]any
	attached    bool
	date        string
	steps       int
	cost        uint64
}

type action func(*execution) error

var (
	errUnmatched = errors.New("classifier action unmatched")
	errDelete    = errors.New("classifier delete")
)

func (e *Engine) Evaluate(ctx context.Context, t model.Torrent) (Decision, error) {
	return e.EvaluateWith(ctx, t, model.ReprocessOptions{})
}

func (e *Engine) ValidateReprocess(opts model.ReprocessOptions) error {
	_, err := e.reprocessFlags(opts)
	return err
}

func (e *Engine) reprocessFlags(opts model.ReprocessOptions) (map[string]any, error) {
	if err := e.ValidateWorkflow(opts.ClassifierWorkflow); err != nil {
		return nil, err
	}
	if e.program == nil {
		return nil, errors.New("classifier not initialized")
	}
	flags := maps.Clone(e.program.source.Flags)
	for name, raw := range opts.ClassifierFlags {
		kind, ok := e.program.source.FlagDefinitions[name]
		if !ok {
			return nil, fmt.Errorf("unknown classifier flag %q", name)
		}
		_, value, err := flagValue(kind, raw)
		if err != nil {
			return nil, fmt.Errorf("flags.%s: %w", name, err)
		}
		flags[name] = value
	}
	return flags, nil
}

func (e *Engine) EvaluateWith(ctx context.Context, t model.Torrent, opts model.ReprocessOptions) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if e.program == nil {
		return Decision{Media: e.classifyLocal(t), Tags: slices.Clone(t.Tags)}, nil
	}
	flags, err := e.reprocessFlags(opts)
	if err != nil {
		return Decision{}, err
	}
	if opts.ClassifierRematch {
		t.Media = model.Media{}
	}
	name := cmp.Or(opts.ClassifierWorkflow, e.program.source.Workflow)
	r := execution{ctx: ctx, t: t, e: e, flags: flags}
	r.Tags = slices.Clone(t.Tags)
	r.Media = model.Media{ContentType: "other"}
	if t.ContentType != "" && model.ValidContentType(t.ContentType) {
		r.Media.ContentType = t.ContentType
	}
	if hasID(t.Media) {
		r.Media.IMDBID = t.IMDBID
		r.Media.TMDBID = t.TMDBID
	}
	if opts.APIsDisabled || !externalAllowed(t) {
		r.flags["apis_enabled"] = false
	}
	if opts.LocalSearchDisabled {
		r.flags["local_search_enabled"] = false
	}
	err = e.program.workflows[name](&r)
	if errors.Is(err, errDelete) {
		r.Delete = true
		r.Enrich = false
		return r.Decision, nil
	}
	if err != nil {
		return Decision{}, fmt.Errorf("classifier workflow %s: %w", name, err)
	}
	r.Enrich = r.Enrich && !r.attached && videoType(r.Media.ContentType) && r.enabled("apis_enabled") && r.enabled("tmdb_enabled")
	return r.Decision, nil
}

func externalAllowed(t model.Torrent) bool {
	return (t.Scope == "" || t.Scope == "public") && !t.Private && !t.Blocked && !t.Hidden
}

func videoType(s string) bool                 { return s == "movie" || s == "tv_show" }
func hasID(m model.Media) bool                { return m.TMDBID > 0 || m.IMDBID != "" }
func (r *execution) enabled(name string) bool { b, _ := r.flags[name].(bool); return b }

func (r *execution) classify() {
	m := r.e.classifyLocal(r.t)
	m.IMDBID = cmp.Or(m.IMDBID, r.t.IMDBID)
	m.TMDBID = cmp.Or(m.TMDBID, r.t.TMDBID)
	r.Media = m
}

func (r *execution) userFilter() error {
	if re := r.e.program.customKeywords["banned"]; re != nil && r.matchesKeyword(re) {
		return errDelete
	}
	kind := r.Media.ContentType
	if kind == "xxx" && r.enabled("delete_xxx") {
		return errDelete
	}
	list := r.flags["delete_content_types"].([]string)
	if slices.Contains(list, kind) || kind == "other" && slices.Contains(list, "unknown") {
		return errDelete
	}
	return nil
}

func (r *execution) matchesKeyword(re *regexp.Regexp) bool {
	if re.MatchString(basePath(r.t.Name, extension(r.t.Name))) {
		return true
	}
	for _, f := range r.t.Files {
		if re.MatchString(basePath(f.Path, extension(f.Path))) {
			return true
		}
	}
	return false
}

func (p *workflowProgram) customized(t model.Torrent, m model.Media) string {
	for _, group := range []string{"xxx", "audiobook", "comic", "ebook", "music", "game", "software", "audio", "video"} {
		match := false
		if re := p.customKeywords[group]; re != nil {
			match = re.MatchString(basePath(t.Name, extension(t.Name)))
		}
		if exts := p.customExtensions[group]; len(exts) > 0 {
			var size uint64
			for _, f := range t.Files {
				if slices.Contains(exts, extension(f.Path)) {
					size += f.Size
				}
			}
			match = match || size > t.TotalSize/2 || len(t.Files) == 0 && slices.Contains(exts, extension(t.Name))
		}
		if match {
			switch group {
			case "audio":
				return "music"
			case "video":
				if m.ContentType == "tv_show" {
					return "tv_show"
				}
				return "movie"
			}
			return group
		}
	}
	return m.ContentType
}

func (r *execution) autoMatch() error {
	if !videoType(r.Media.ContentType) || r.attached {
		return nil
	}
	for _, local := range []bool{true, false} {
		for _, id := range []bool{true, false} {
			err := r.match(local, id)
			if !errors.Is(err, errUnmatched) {
				return err
			}
		}
	}
	return nil
}

func (r *execution) match(local, byID bool) error {
	if r.attached {
		return nil
	}
	m := r.Media
	if byID && !hasID(m) || !byID && m.Title == "" {
		return errUnmatched
	}
	if !local {
		if !r.enabled("apis_enabled") || !r.enabled("tmdb_enabled") || !videoType(m.ContentType) {
			return errUnmatched
		}
		r.Enrich = true
		return nil
	}
	if !r.enabled("local_search_enabled") {
		return errUnmatched
	}
	hit := r.t.Media
	found := hasID(hit) && (hit.Overview != "" || hit.PosterPath != "") && hit.ContentType == m.ContentType
	if found && byID {
		found = (m.TMDBID > 0 && m.TMDBID == hit.TMDBID) || (m.IMDBID != "" && m.IMDBID == hit.IMDBID)
	}
	if found && !byID {
		found = normalize(m.Title) == normalize(hit.Title) && (m.Year == 0 || m.Year == hit.Year)
	}
	if !found && r.e.lookup != nil {
		var err error
		hit, found, err = r.e.lookup(r.ctx, cmp.Or(r.t.Scope, "public"), m, byID)
		if err != nil {
			return err
		}
	}
	if !found || hit.ContentType != "" && m.ContentType != "other" && hit.ContentType != m.ContentType {
		return errUnmatched
	}
	if m.IMDBID != "" && hit.IMDBID != "" && m.IMDBID != hit.IMDBID || m.TMDBID != 0 && hit.TMDBID != 0 && m.TMDBID != hit.TMDBID {
		return errUnmatched
	}
	if m.ContentType == "other" && model.ValidContentType(hit.ContentType) {
		m.ContentType = hit.ContentType
	}
	r.Media = mergeContent(m, hit)
	r.attached = true
	r.Enrich = false
	return nil
}

var fullDateRE = regexp.MustCompile(`(?i)\b(?:\d{4}[-./_ ](?:\d{1,2}|[a-z]{3,9})[-./_ ]\d{1,2}|\d{1,2}[-./_ ](?:\d{1,2}|[a-z]{3,9})[-./_ ]\d{4}|[a-z]{3,9}[-./_ ]\d{1,2},?[-./_ ]\d{4}|\d{8})\b`)
var dateSeparators = strings.NewReplacer("-", " ", ".", " ", "/", " ", "_", " ", ",", "")

func (r *execution) parseDate() error {
	raw := dateSeparators.Replace(fullDateRE.FindString(clean(r.t.Name)))
	if raw == "" {
		return errUnmatched
	}
	for _, layout := range []string{"2006 1 2", "20060102", "2 1 2006", "1 2 2006", "Jan 2 2006", "January 2 2006", "2 Jan 2006", "2 January 2006", "2006 Jan 2", "2006 January 2"} {
		d, err := time.Parse(layout, raw)
		if err == nil && d.Year() >= 1800 && d.Year() <= 2099 {
			r.date = d.Format("2006-01-02")
			r.Media.Year = cmp.Or(r.Media.Year, d.Year())
			return nil
		}
	}
	return errUnmatched
}

func (r *execution) parseVideo() error {
	m := r.e.classifyLocal(r.t)
	if !videoType(m.ContentType) && !videoType(r.Media.ContentType) && m.Year == 0 {
		return errUnmatched
	}
	if r.Media.ContentType != "other" {
		m.ContentType = r.Media.ContentType
	} else if m.ContentType == "other" {
		m.ContentType = "movie"
	}
	if r.attached {
		m = mergeContent(m, r.Media)
	}
	m.Year = cmp.Or(m.Year, r.Media.Year)
	m.TMDBID = cmp.Or(m.TMDBID, r.Media.TMDBID)
	m.IMDBID = cmp.Or(m.IMDBID, r.Media.IMDBID)
	r.Media = m
	return nil
}
