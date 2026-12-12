package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"

	"magnetharvester/internal/model"
)

type gqlMap = map[string]any

type gqlReadsKey struct{}
type gqlRead struct {
	params model.Search
	get    func() (model.Result, error)
}
type gqlReads struct {
	sync.Mutex
	entries []gqlRead
}

// A request has at most four reads. Identical aliases or listSources and
// suggestTags share one backend call without caching across users.
func (a api) gqlRead(ctx context.Context, p model.Search) (model.Result, error) {
	cache := ctx.Value(gqlReadsKey{}).(*gqlReads)
	cache.Lock()
	for _, entry := range cache.entries {
		if reflect.DeepEqual(entry.params, p) {
			cache.Unlock()
			return entry.get()
		}
	}
	get := sync.OnceValues(func() (model.Result, error) { return a.backend.Search(ctx, p) })
	cache.entries = append(cache.entries, gqlRead{p, get})
	cache.Unlock()
	return get()
}

func gqlObject(name string, fields gql.Fields) *gql.Object {
	return gql.NewObject(gql.ObjectConfig{Name: name, Fields: fields})
}
func gqlInput(name string, fields gql.InputObjectConfigFieldMap) *gql.InputObject {
	return gql.NewInputObject(gql.InputObjectConfig{Name: name, Fields: fields})
}
func gqlEnum(name, values string) *gql.Enum {
	m := gql.EnumValueConfigMap{}
	for v := range strings.FieldsSeq(values) {
		m[v] = &gql.EnumValueConfig{Value: v}
	}
	e := gql.NewEnum(gql.EnumConfig{Name: name, Values: m})
	// graphql-go initializes enum lookup tables lazily, without locking.
	e.ParseValue("")
	e.Serialize("")
	return e
}
func gqlFields(fields gql.Fields, t gql.Output, names string) gql.Fields {
	for key := range strings.FieldsSeq(names) {
		fields[key] = &gql.Field{Type: t}
	}
	return fields
}
func gqlGroup(t *gql.Object) *gql.Field {
	return &gql.Field{Type: t, Resolve: func(gql.ResolveParams) (any, error) { return true, nil }}
}

func (a api) gqlAdminGroup(t *gql.Object) *gql.Field {
	return &gql.Field{Type: t, Resolve: func(r gql.ResolveParams) (any, error) {
		if !isAdmin(r.Context) {
			return nil, errors.New("administrator access required")
		}
		if a.backend.Stats().Mode == "basic" {
			return nil, errors.New("full mode required")
		}
		return true, nil
	}}
}

func (a api) graphql() http.HandlerFunc {
	file := gqlFileSchema()
	query := gqlObject("Query", gql.Fields{
		"version":        {Type: gql.String, Resolve: func(gql.ResolveParams) (any, error) { return "MagnetHarvester", nil }},
		"torrentContent": gqlGroup(a.contentQuery(file)),
		"torrent":        gqlGroup(a.torrentQuery(file)),
		"queue":          a.gqlAdminGroup(a.queueQuery()),
		"health":         a.healthField(), "workers": a.workersField(),
	})
	mutation := gqlObject("Mutation", gql.Fields{
		"torrent": a.gqlAdminGroup(a.torrentMutation()),
		"queue":   a.gqlAdminGroup(a.queueMutation()),
	})
	schema, err := gql.NewSchema(gql.SchemaConfig{Query: query, Mutation: mutation})
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query         string
			Variables     gqlMap
			OperationName string
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Query == "" {
			problem(w, 400, "需要包含 query 的 JSON 请求")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		ctx = context.WithValue(ctx, gqlReadsKey{}, new(gqlReads))
		doc, err := parser.Parse(parser.ParseParams{Source: body.Query})
		if err == nil {
			err = checkGraphQL(doc, body.OperationName)
		}
		if err != nil {
			respond(w, 200, &gql.Result{Errors: gqlerrors.FormatErrors(err)})
			return
		}
		if check := gql.ValidateDocument(&schema, doc, nil); !check.IsValid {
			respond(w, 200, &gql.Result{Errors: check.Errors})
			return
		}
		if err := validateMutationInputs(doc, &schema, body.OperationName, body.Variables); err != nil {
			respond(w, 200, &gql.Result{Errors: gqlerrors.FormatErrors(err)})
			return
		}
		respond(w, 200, gql.Execute(gql.ExecuteParams{Context: ctx, Schema: schema, AST: doc, Args: body.Variables, OperationName: body.OperationName}))
	}
}

// graphql-go accepts non-Boolean JSON as booleans and rounds numeric inputs.
// Mutations, especially purge, require unambiguous JSON types before coercion.
func validateMutationInputs(doc *ast.Document, schema *gql.Schema, op string, vars gqlMap) error {
	for _, def := range doc.Definitions {
		d, ok := def.(*ast.OperationDefinition)
		if !ok || d.Operation != "mutation" || op != "" && (d.Name == nil || d.Name.Value != op) {
			continue
		}
		for _, v := range d.VariableDefinitions {
			if !validMutationValue(variableType(schema, v.Type), vars[v.Variable.Name.Value]) {
				return errors.New("invalid mutation variable")
			}
		}
	}
	return nil
}

func variableType(schema *gql.Schema, t ast.Type) gql.Type {
	switch part := t.(type) {
	case *ast.NonNull:
		return variableType(schema, part.Type)
	case *ast.List:
		return gql.NewList(variableType(schema, part.Type))
	case *ast.Named:
		return schema.Type(part.Name.Value)
	}
	return nil
}

func validMutationValue(t gql.Type, v any) bool {
	if v == nil {
		return true
	} // Required arguments are checked by graphql-go.
	switch x := t.(type) {
	case *gql.NonNull:
		return validMutationValue(x.OfType, v)
	case *gql.List:
		list, ok := v.([]any)
		if !ok {
			return validMutationValue(x.OfType, v)
		}
		if len(list) > 100 {
			return false
		}
		for _, item := range list {
			if !validMutationValue(x.OfType, item) {
				return false
			}
		}
		return true
	case *gql.InputObject:
		obj, ok := v.(gqlMap)
		if !ok {
			return false
		}
		for key, raw := range obj {
			field := x.Fields()[key]
			if field == nil || x.Name() == "QueuePurgeJobsInput" && raw == nil || !validMutationValue(field.Type, raw) {
				return false
			}
		}
		return true
	case *gql.Scalar:
		switch x.Name() {
		case "Boolean":
			_, ok := v.(bool)
			return ok
		case "Int":
			n, ok := v.(float64)
			return ok && n == math.Trunc(n)
		case "String":
			_, ok := v.(string)
			return ok
		}
	}
	return true
}

// Count expanded selections before executing a mutation. In particular,
// aliases and fragments cannot turn one write into a partially applied batch.
func checkGraphQL(doc *ast.Document, operation string) error {
	fragments := map[string]ast.Definition{}
	for _, d := range doc.Definitions {
		if f, ok := d.(*ast.FragmentDefinition); ok {
			fragments[f.Name.Value] = f
		}
	}
	var fields, reads, writes, cost int
	var visit func(*ast.SelectionSet, int, int) bool
	visit = func(s *ast.SelectionSet, depth, weight int) bool {
		if s == nil {
			return true
		}
		if depth > 24 {
			return false
		}
		for _, sel := range s.Selections {
			fields++
			cost += weight
			nextWeight := weight
			nested := sel.GetSelectionSet()
			switch f := sel.(type) {
			case *ast.FragmentSpread:
				if def := fragments[f.Name.Value]; def != nil {
					nested = def.GetSelectionSet()
				}
			case *ast.Field:
				switch f.Name.Value {
				case "search", "listSources", "suggestTags", "jobs", "metrics":
					reads++
				case "files":
					if len(f.Arguments) != 0 {
						reads++
					} else {
						nextWeight = 10000
					}
				case "items":
					nextWeight = 100
				case "buckets":
					nextWeight = 5000
				case "setTags", "putTags", "deleteTags", "reprocess", "delete", "purgeJobs", "enqueueReprocessTorrentsBatch":
					writes++
				}
			}
			if fields > 512 || reads > 4 || writes > 1 || cost > 150000 || !visit(nested, depth+1, nextWeight) {
				return false
			}
		}
		return true
	}
	for _, d := range doc.Definitions {
		if op, ok := d.(*ast.OperationDefinition); ok && (operation == "" || op.Name != nil && op.Name.Value == operation) {
			if !visit(op.SelectionSet, 0, 1) {
				return errors.New("request exceeds selection or operation budget")
			}
		}
	}
	return nil
}

func gqlSkip(directives []*ast.Directive, vars gqlMap) bool {
	for _, d := range directives {
		if len(d.Arguments) != 1 {
			continue
		}
		var value bool
		switch arg := d.Arguments[0].Value.(type) {
		case *ast.Variable:
			value, _ = vars[arg.Name.Value].(bool)
		case *ast.BooleanValue:
			value = arg.Value
		default:
			continue
		}
		if d.Name.Value == "skip" && value || d.Name.Value == "include" && !value {
			return true
		}
	}
	return false
}

// Use original field names across aliases and fragments. Catalog results are
// hydrated by one backend search, never by a detail lookup for each item.
func selectedFields(info gql.ResolveInfo) map[string]bool {
	fields, seen := map[string]bool{}, map[string]bool{}
	var visit func(*ast.SelectionSet)
	visit = func(s *ast.SelectionSet) {
		if s == nil {
			return
		}
		for _, sel := range s.Selections {
			switch f := sel.(type) {
			case *ast.Field:
				if gqlSkip(f.Directives, info.VariableValues) {
					continue
				}
				fields[f.Name.Value] = true
			case *ast.InlineFragment:
				if gqlSkip(f.Directives, info.VariableValues) {
					continue
				}
			case *ast.FragmentSpread:
				if gqlSkip(f.Directives, info.VariableValues) {
					continue
				}
				name := f.Name.Value
				if def := info.Fragments[name]; def != nil && !seen[name] {
					seen[name] = true
					visit(def.GetSelectionSet())
				}
			}
			visit(sel.GetSelectionSet())
		}
	}
	for _, f := range info.FieldASTs {
		visit(f.SelectionSet)
	}
	return fields
}

func (a api) healthField() *gql.Field {
	status := gqlEnum("HealthStatus", "unknown inactive up down")
	check := gqlObject("HealthCheck", gqlFields(gql.Fields{"status": {Type: status}}, gql.String, "key timestamp error"))
	return &gql.Field{Type: gqlObject("HealthQuery", gql.Fields{"status": {Type: status}, "checks": {Type: gql.NewList(check)}}),
		Resolve: func(gql.ResolveParams) (any, error) {
			state := "down"
			if a.backend.Stats().DatabaseOK {
				state = "up"
			}
			return gqlMap{"status": state, "checks": []gqlMap{{"key": "clickhouse", "status": state, "timestamp": time.Now().UTC().Format(time.RFC3339)}}}, nil
		}}
}
func (a api) workersField() *gql.Field {
	worker := gqlObject("Worker", gql.Fields{"key": {Type: gql.String}, "started": {Type: gql.Boolean}})
	list := gqlObject("WorkersListAllQueryResult", gql.Fields{"workers": {Type: gql.NewList(worker)}})
	return &gql.Field{Type: gqlObject("WorkersQuery", gql.Fields{"listAll": {Type: list}}), Resolve: func(gql.ResolveParams) (any, error) {
		stats := a.backend.Stats()
		return gqlMap{"listAll": gqlMap{"workers": []gqlMap{
			{"key": "http_server", "started": true},
			{"key": "dht_crawler", "started": stats.CrawlerEnabled},
			{"key": "queue_server", "started": stats.ProcessorEnabled},
			{"key": "i2p", "started": stats.I2PEnabled},
		}}}, nil
	}}
}
