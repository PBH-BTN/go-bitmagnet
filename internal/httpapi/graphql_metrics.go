package httpapi

import (
	"errors"
	"strconv"
	"time"

	gql "github.com/graphql-go/graphql"

	"magnetharvester/internal/model"
)

var (
	bucketType   = gqlEnum("MetricsBucketDuration", "minute hour day")
	durationType = gql.NewScalar(gql.ScalarConfig{Name: "Duration", Serialize: func(raw any) any {
		d, ok := raw.(*time.Duration)
		if !ok || d == nil || *d < 0 {
			return nil
		}
		return "PT" + strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "S"
	}})
)

func (a api) metricsField(queue bool) *gql.Field {
	prefix := "TorrentMetrics"
	input := gql.InputObjectConfigFieldMap{"sources": {Type: gql.NewList(gql.NewNonNull(gql.String))}, "scope": {Type: gql.String}}
	fields := gql.Fields{"source": {Type: gql.String}, "bucket": {Type: gql.DateTime}, "updated": {Type: gql.Boolean}}
	if queue {
		prefix = "QueueMetrics"
		input = gqlFilterFields()
		fields = gql.Fields{"queue": {Type: gql.String}, "status": {Type: jobStatusType},
			"createdAtBucket": {Type: gql.DateTime}, "ranAtBucket": {Type: gql.DateTime}, "latency": {Type: durationType}}
	}
	fields["count"] = &gql.Field{Type: gql.Int}
	input["bucketDuration"] = &gql.InputObjectFieldConfig{Type: gql.NewNonNull(bucketType)}
	input["startTime"] = &gql.InputObjectFieldConfig{Type: gql.DateTime}
	input["endTime"] = &gql.InputObjectFieldConfig{Type: gql.DateTime}
	result := gqlObject(prefix+"QueryResult", gql.Fields{"buckets": {Type: gql.NewList(gqlObject(prefix+"Bucket", fields))}})
	return gqlWithInput(result, gqlInput(prefix+"QueryInput", input), func(r gql.ResolveParams) (any, error) {
		return a.resolveMetrics(r, queue)
	})
}

func gqlMetricQuery(in gqlMap, queue bool) (model.MetricQuery, error) {
	var p model.MetricQuery
	var err error
	if queue {
		p.JobFilter, _, err = gqlJobFilter(in)
	} else {
		scope, _ := in["scope"].(string)
		p.Scope, err = readScope(scope)
		if err == nil {
			p.Sources, err = gqlNames(in["sources"])
		}
	}
	if err != nil {
		return p, err
	}
	p.BucketDuration, _ = in["bucketDuration"].(string)
	p.StartTime, _ = in["startTime"].(time.Time)
	p.EndTime, _ = in["endTime"].(time.Time)
	if in["startTime"] != nil && p.StartTime.IsZero() || in["endTime"] != nil && p.EndTime.IsZero() {
		return p, errors.New("invalid timestamp")
	}
	if _, err := p.Normalize(); err != nil {
		return p, errors.New("invalid metric time range, maximum 5000 intervals")
	}
	return p, nil
}

func (a api) resolveMetrics(r gql.ResolveParams, queue bool) (any, error) {
	jobs, err := a.jobsBackend(r, queue)
	if err != nil {
		return nil, err
	}
	in, _ := r.Args["input"].(gqlMap)
	p, err := gqlMetricQuery(in, queue)
	if err != nil {
		return nil, err
	}
	rows := []gqlMap{}
	if queue {
		buckets, err := jobs.QueueMetrics(r.Context, p)
		if err != nil {
			return nil, errors.New("queue metrics unavailable")
		}
		for _, b := range buckets {
			rows = append(rows, gqlMap{"queue": b.Queue, "status": b.Status, "createdAtBucket": b.CreatedAtBucket, "ranAtBucket": b.RanAtBucket, "latency": b.Latency, "count": b.Count})
		}
	} else {
		buckets, err := jobs.TorrentMetrics(r.Context, p)
		if err != nil {
			return nil, errors.New("torrent metrics unavailable")
		}
		for _, b := range buckets {
			rows = append(rows, gqlMap{"source": b.Source, "bucket": b.Bucket, "updated": b.Updated, "count": b.Count})
		}
	}
	return gqlMap{"buckets": rows}, nil
}
