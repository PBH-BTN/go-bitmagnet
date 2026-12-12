package httpapi

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"

	"magnetharvester/internal/model"
)

var (
	voidType      = gql.NewScalar(gql.ScalarConfig{Name: "Void", Serialize: func(any) any { return nil }})
	jobStatusType = gqlEnum("QueueJobStatus", "pending retry failed processed")
)

func gqlWithInput(result gql.Output, input gql.Input, resolve gql.FieldResolveFn) *gql.Field {
	return &gql.Field{Type: result, Args: gql.FieldConfigArgument{"input": {Type: gql.NewNonNull(input)}}, Resolve: resolve}
}

func gqlFilterFields() gql.InputObjectConfigFieldMap {
	return gql.InputObjectConfigFieldMap{
		"queues":   {Type: gql.NewList(gql.NewNonNull(gql.String))},
		"statuses": {Type: gql.NewList(gql.NewNonNull(jobStatusType))},
	}
}

func (a api) queueQuery() *gql.Object {
	filter := gqlFilterFields()
	facets, aggs := gql.InputObjectConfigFieldMap{}, gql.Fields{}
	for name, t := range map[string]gql.Type{"queue": gql.String, "status": jobStatusType} {
		base := "QueueJob" + strings.ToUpper(name[:1]) + name[1:]
		facets[name] = &gql.InputObjectFieldConfig{Type: gqlInput(base+"FacetInput", gql.InputObjectConfigFieldMap{
			"filter": {Type: gql.NewList(gql.NewNonNull(t))}, "aggregate": {Type: gql.Boolean},
		})}
		aggs[name] = &gql.Field{Type: gql.NewList(gqlObject(base+"Agg", gql.Fields{
			"value": {Type: t}, "label": {Type: gql.String}, "count": {Type: gql.Int},
		}))}
	}
	for name, f := range gqlPageFields() {
		switch name {
		case "limit", "page", "offset", "totalCount", "hasNextPage":
			filter[name] = f
		}
	}
	filter["facets"] = &gql.InputObjectFieldConfig{Type: gqlInput("QueueJobsFacetsInput", facets)}
	filter["orderBy"] = &gql.InputObjectFieldConfig{Type: gqlOrderInput("QueueJobs", "created_at ran_at priority")}
	jobFields := gql.Fields{"id": {Type: gql.ID}, "status": {Type: jobStatusType}, "running": {Type: gql.Boolean}}
	gqlFields(jobFields, gql.String, "queue payload error")
	gqlFields(jobFields, gql.Int, "priority retries maxRetries processed")
	gqlFields(jobFields, gql.DateTime, "runAfter ranAt createdAt")
	result := gqlObject("QueueJobsQueryResult", gql.Fields{
		"totalCount": {Type: gql.Int}, "hasNextPage": {Type: gql.Boolean}, "items": {Type: gql.NewList(gqlObject("QueueJob", jobFields))},
		"aggregations": {Type: gqlObject("QueueJobsAggregations", aggs)},
	})
	return gqlObject("QueueQuery", gql.Fields{
		"jobs":    gqlWithInput(result, gqlInput("QueueJobsQueryInput", filter), a.resolveJobs),
		"metrics": a.metricsField(true),
	})
}

func gqlReprocessFields() gql.InputObjectConfigFieldMap {
	return gql.InputObjectConfigFieldMap{
		"scope": {Type: gql.String}, "classifierWorkflow": {Type: gql.String}, "classifierRematch": {Type: gql.Boolean}, "classifierFlags": {Type: gql.String},
		"apisDisabled": {Type: gql.Boolean}, "localSearchDisabled": {Type: gql.Boolean},
	}
}
func (a api) queueMutation() *gql.Object {
	batch := gqlReprocessFields()
	batch["batchSize"] = &gql.InputObjectFieldConfig{Type: gql.Int}
	batch["chunkSize"] = &gql.InputObjectFieldConfig{Type: gql.Int}
	batch["purge"] = &gql.InputObjectFieldConfig{Type: gql.Boolean}
	batch["orphans"] = &gql.InputObjectFieldConfig{Type: gql.Boolean}
	batch["contentTypes"] = &gql.InputObjectFieldConfig{Type: gql.NewList(contentType)}
	enqueue := gqlInput("QueueEnqueueReprocessTorrentsBatchInput", batch)
	return gqlObject("QueueMutation", gql.Fields{
		"purgeJobs":                     gqlWithInput(voidType, gqlInput("QueuePurgeJobsInput", gqlFilterFields()), a.resolveQueueMutation),
		"enqueueReprocessTorrentsBatch": {Type: voidType, Args: gql.FieldConfigArgument{"input": {Type: enqueue}}, Resolve: a.resolveQueueMutation},
	})
}

func (a api) jobsBackend(r gql.ResolveParams, admin bool) (model.Jobs, error) {
	if admin && !isAdmin(r.Context) {
		return nil, errors.New("administrator access required")
	}
	jobs, ok := a.backend.(model.Jobs)
	if !ok || a.backend.Stats().Mode == "basic" {
		return nil, errors.New("queue or metrics unavailable")
	}
	return jobs, nil
}

func gqlNames(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	names := gqlList(raw)
	if len(names) > 64 {
		return nil, errors.New("too many filter values")
	}
	for _, name := range names {
		if len(name) > 256 || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
			return nil, errors.New("invalid filter value")
		}
	}
	return names, nil
}

// Top-level restrictions and facets intersect. An empty intersection must
// never be passed as an unfiltered request to the job store.
func gqlJobFilter(in gqlMap) (model.JobFilter, bool, error) {
	var filter model.JobFilter
	facets, _ := in["facets"].(gqlMap)
	for _, key := range []string{"queue", "status"} {
		name, dest := "queues", &filter.Queues
		if key == "status" {
			name, dest = "statuses", &filter.Statuses
		}
		base, err := gqlNames(in[name])
		if err != nil {
			return filter, false, err
		}
		facet, _ := facets[key].(gqlMap)
		selected, err := gqlNames(facet["filter"])
		if err != nil {
			return filter, false, err
		}
		switch {
		case len(selected) == 0:
			*dest = base
		case len(base) == 0:
			*dest = selected
		default:
			for _, s := range base {
				if slices.Contains(selected, s) {
					*dest = append(*dest, s)
				}
			}
			if len(*dest) == 0 {
				return filter, false, nil
			}
		}
	}
	if !filter.Valid() {
		return filter, false, errors.New("invalid queue filter")
	}
	return filter, true, nil
}

func (a api) resolveJobs(r gql.ResolveParams) (any, error) {
	jobs, err := a.jobsBackend(r, true)
	if err != nil {
		return nil, err
	}
	in, _ := r.Args["input"].(gqlMap)
	if in == nil {
		return nil, errors.New("missing job input")
	}
	if in["limit"] == nil {
		in = maps.Clone(in)
		in["limit"] = 10
	}
	page, err := gqlPage(in)
	if err != nil {
		return nil, err
	}
	filter, matches, err := gqlJobFilter(in)
	if err != nil {
		return nil, err
	}
	params := model.JobQuery{Limit: page.Limit, Offset: page.Offset, JobFilter: filter}
	order, _ := in["orderBy"].([]any)
	if len(order) > 3 {
		return nil, errors.New("too many sort fields")
	}
	seen := map[string]bool{}
	for _, item := range order {
		values, _ := item.(gqlMap)
		key, _ := values["field"].(string)
		desc, _ := values["descending"].(bool)
		if key == "" || seen[key] {
			return nil, errors.New("invalid sort fields")
		}
		seen[key] = true
		params.OrderBy = append(params.OrderBy, model.JobOrder{Field: key, Descending: desc})
	}
	var result model.JobPage
	if matches {
		result, err = jobs.Jobs(r.Context, params)
		if err != nil {
			return nil, errors.New("queue unavailable")
		}
	}
	items := make([]gqlMap, 0, len(result.Items))
	for _, j := range result.Items {
		items = append(items, gqlMap{"id": j.ID, "queue": j.Queue, "status": j.Status, "payload": j.Payload, "priority": j.Priority,
			"retries": j.Retries, "maxRetries": j.MaxRetries, "createdAt": j.CreatedAt, "runAfter": j.RunAfter,
			"ranAt": j.RanAt, "error": gqlOptional(j.Error), "processed": j.Processed, "running": j.Running})
	}
	aggs := gqlMap{}
	for _, key := range []string{"queue", "status"} {
		list := []gqlMap{}
		for _, b := range result.Facets[key] {
			list = append(list, gqlMap{"value": b.Value, "label": b.Value, "count": b.Count})
		}
		aggs[key] = list
	}
	return gqlMap{"items": items, "totalCount": result.Total, "hasNextPage": result.HasMore, "aggregations": aggs}, nil
}

func gqlReprocessOptions(in gqlMap) (model.ReprocessOptions, error) {
	var opts model.ReprocessOptions
	if raw, ok := in["classifierFlags"].(string); ok {
		if len(raw) > 8192 || json.Unmarshal([]byte(raw), &opts.ClassifierFlags) != nil || opts.ClassifierFlags == nil {
			return opts, errors.New("classifierFlags must be a JSON object under 8 KiB")
		}
	}
	opts.ClassifierWorkflow, _ = in["classifierWorkflow"].(string)
	if len(opts.ClassifierWorkflow) > 128 || strings.TrimSpace(opts.ClassifierWorkflow) != opts.ClassifierWorkflow || strings.ContainsAny(opts.ClassifierWorkflow, "\r\n\x00") {
		return opts, errors.New("invalid workflow name")
	}
	opts.ClassifierRematch, _ = in["classifierRematch"].(bool)
	opts.APIsDisabled, _ = in["apisDisabled"].(bool)
	opts.LocalSearchDisabled, _ = in["localSearchDisabled"].(bool)
	return opts, nil
}

func gqlBatchOptions(in gqlMap) (model.BatchOptions, error) {
	var opts model.BatchOptions
	var err error
	scope, _ := in["scope"].(string)
	if opts.Scope, err = readScope(scope); err != nil {
		return opts, err
	}
	if opts.ReprocessOptions, err = gqlReprocessOptions(in); err != nil {
		return opts, err
	}
	opts.Purge, _ = in["purge"].(bool)
	opts.Orphans, _ = in["orphans"].(bool)
	if n, ok := in["batchSize"].(int); ok {
		if n == 0 {
			return opts, errors.New("invalid batchSize")
		}
		opts.BatchSize = n
	}
	if n, ok := in["chunkSize"].(int); ok {
		if n == 0 {
			return opts, errors.New("invalid chunkSize")
		}
		opts.ChunkSize = n
	}
	if in["contentTypes"] != nil {
		opts.ContentTypes = gqlList(in["contentTypes"])
	}
	if opts.Normalize() != nil {
		return opts, errors.New("invalid reprocessing options")
	}
	return opts, nil
}

func (a api) resolveQueueMutation(r gql.ResolveParams) (any, error) {
	jobs, err := a.jobsBackend(r, true)
	if err != nil {
		return nil, err
	}
	input, _ := r.Args["input"].(gqlMap)
	switch r.Info.FieldName {
	case "purgeJobs":
		if input == nil {
			return nil, errors.New("purgeJobs requires explicit input")
		}
		// An explicit {} means all jobs. Dropping a missing filter variable
		// or converting an empty list to an unrestricted purge is unsafe.
		for _, f := range r.Info.FieldASTs {
			for _, arg := range f.Arguments {
				if obj, ok := arg.Value.(*ast.ObjectValue); ok && len(obj.Fields) != len(input) {
					return nil, errors.New("missing purge filter")
				}
			}
		}
		filter, _, err := gqlJobFilter(input)
		if err != nil {
			return nil, err
		}
		if input["queues"] != nil && len(filter.Queues) == 0 || input["statuses"] != nil && len(filter.Statuses) == 0 {
			return nil, errors.New("empty purge filter")
		}
		if _, err = jobs.PurgeJobs(r.Context, filter); err != nil {
			return nil, errors.New("purge not confirmed")
		}
	case "enqueueReprocessTorrentsBatch":
		opts, err := gqlBatchOptions(input)
		if err != nil {
			return nil, err
		}
		if _, err = jobs.Enqueue(r.Context, opts); err != nil {
			return nil, errors.New("enqueue not confirmed")
		}
	default:
		return nil, errors.New("unknown queue operation")
	}
	return nil, nil
}
