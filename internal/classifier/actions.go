package classifier

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"magnetharvester/internal/model"
)

var literals = map[string]action{
	"delete":                         func(*execution) error { return errDelete },
	"unmatched":                      func(*execution) error { return errUnmatched },
	"parse_date":                     (*execution).parseDate,
	"parse_video_content":            (*execution).parseVideo,
	"attach_local_content_by_id":     func(r *execution) error { return r.match(true, true) },
	"attach_local_content_by_search": func(r *execution) error { return r.match(true, false) },
	"attach_tmdb_content_by_id":      func(r *execution) error { return r.match(false, true) },
	"attach_tmdb_content_by_search":  func(r *execution) error { return r.match(false, false) },
	"classify":                       func(r *execution) error { r.classify(); return nil },
	"apply_filters":                  (*execution).userFilter,
	"auto_match":                     (*execution).autoMatch,
}

func (c *compiler) compileAction(raw any, depth int) (action, error) {
	c.nodes++
	if depth > 48 || c.nodes > 4096 {
		return nil, errors.New("classifier action limit exceeded")
	}
	a, err := c.buildAction(raw, depth)
	if err != nil {
		return nil, err
	}
	return func(r *execution) error {
		r.steps++
		if r.steps > 4096 {
			return errors.New("workflow exceeded 4096 steps")
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		return a(r)
	}, nil
}

func (c *compiler) buildAction(raw any, depth int) (action, error) {
	switch v := raw.(type) {
	case string:
		if a, ok := literals[v]; ok {
			return a, nil
		}
		if _, ok := c.p.source.Actions[v]; ok {
			return c.references("run_action", v)
		}
	case []any:
		return c.sequence(v, depth, false)
	case map[string]any:
		if len(v) != 1 {
			return nil, errors.New("action must have exactly one key")
		}
		for name, payload := range v {
			switch name {
			case "if_else":
				return c.conditional(payload, depth)
			case "find_match":
				items, ok := payload.([]any)
				if !ok {
					items = []any{payload}
				}
				return c.sequence(items, depth, true)
			case "run_workflow", "run_action":
				return c.references(name, payload)
			case "add_tag", "remove_tag":
				return tagAction(name, payload)
			case "set_content_type":
				kind, ok := payload.(string)
				if kind == "unknown" {
					kind = "other"
				}
				if !ok || !model.ValidContentType(kind) {
					return nil, fmt.Errorf("invalid set_content_type %v", payload)
				}
				return func(r *execution) error {
					if r.Media.ContentType != kind {
						r.attached = false
						r.Enrich = false
					}
					r.Media.ContentType = kind
					return nil
				}, nil
			}
			return nil, fmt.Errorf("unknown classifier action %q", name)
		}
	}
	return nil, fmt.Errorf("invalid classifier action %v", raw)
}

func (c *compiler) sequence(items []any, depth int, first bool) (action, error) {
	steps := make([]action, len(items))
	for i, item := range items {
		a, err := c.compileAction(item, depth+1)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		steps[i] = a
	}
	return func(r *execution) error {
		for i, a := range steps {
			// Updates use copy-on-write slices. A branch which ends in
			// unmatched leaves no tags, lookup request or media changes.
			before, attached, date := r.Decision, r.attached, r.date
			err := a(r)
			if first && errors.Is(err, errUnmatched) {
				r.Decision, r.attached, r.date = before, attached, date
				continue
			}
			if err != nil {
				return fmt.Errorf("step %d: %w", i+1, err)
			}
			if first {
				return nil
			}
		}
		return nil
	}, nil
}

func (c *compiler) conditional(raw any, depth int) (action, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("if_else requires an object")
	}
	for key := range obj {
		if key != "if_action" && key != "else_action" && key != "condition" {
			return nil, fmt.Errorf("unknown if_else field %q", key)
		}
	}
	check, err := c.condition(obj["condition"], depth+1)
	if err != nil {
		return nil, fmt.Errorf("condition: %w", err)
	}
	var yes, no action
	if v := obj["if_action"]; v != nil {
		yes, err = c.compileAction(v, depth+1)
		if err != nil {
			return nil, fmt.Errorf("if_action: %w", err)
		}
	}
	if v := obj["else_action"]; v != nil {
		no, err = c.compileAction(v, depth+1)
		if err != nil {
			return nil, fmt.Errorf("else_action: %w", err)
		}
	}
	return func(r *execution) error {
		ok, err := check(r)
		if err != nil {
			return fmt.Errorf("condition: %w", err)
		}
		if ok && yes != nil {
			return yes(r)
		}
		if !ok && no != nil {
			return no(r)
		}
		return nil
	}, nil
}

func (c *compiler) references(op string, payload any) (action, error) {
	names, err := stringsOf(payload, true)
	if err != nil || len(names) == 0 {
		return nil, fmt.Errorf("%s expects at least one name", op)
	}
	prefix, sources, compiled := "workflows", c.p.source.Workflows, c.p.workflows
	if op == "run_action" {
		prefix, sources, compiled = "actions", c.p.source.Actions, c.p.actions
	}
	for _, name := range names {
		if _, ok := sources[name]; !ok {
			return nil, fmt.Errorf("%s: no such name %q", op, name)
		}
		c.edges[c.current] = append(c.edges[c.current], prefix+"."+name)
	}
	return func(r *execution) error {
		for _, name := range names {
			if err := compiled[name](r); err != nil {
				return fmt.Errorf("%s %q: %w", op, name, err)
			}
		}
		return nil
	}, nil
}

func tagAction(op string, payload any) (action, error) {
	tags, err := stringsOf(payload, true)
	if err != nil || len(tags) == 0 || len(tags) > 64 {
		return nil, fmt.Errorf("%s expects 1 to 64 tags", op)
	}
	for _, tag := range tags {
		if tag == "" || len(tag) > 96 || strings.TrimSpace(tag) != tag || strings.ContainsAny(tag, ",\x00\r\n\t") {
			return nil, fmt.Errorf("invalid tag %q", tag)
		}
	}
	return func(r *execution) error {
		out := slices.Clone(r.Tags)
		for _, tag := range tags {
			i := slices.Index(out, tag)
			if op == "remove_tag" {
				if i >= 0 {
					out = slices.Delete(out, i, i+1)
				}
			} else if i < 0 {
				out = append(out, tag)
			}
		}
		if len(out) > 64 {
			return errors.New("too many tags")
		}
		r.Tags = out
		return nil
	}, nil
}
