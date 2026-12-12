package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"magnetharvester/internal/jobs"
	"magnetharvester/internal/model"
)

type jobsFixture struct {
	*compatDB
	*jobs.Store
	metrics []model.MetricQuery
}

func (d *jobsFixture) TorrentMetrics(_ context.Context, p model.MetricQuery) ([]model.TorrentBucket, error) {
	d.metrics = append(d.metrics, p)
	return []model.TorrentBucket{{Source: "dht", Bucket: p.StartTime, Updated: true, Count: 42}}, nil
}

func newJobsFixture(t *testing.T) *jobsFixture {
	t.Helper()
	store, err := jobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return &jobsFixture{compatDB: compatFixture(), Store: store}
}

const (
	enqueueQuery = `mutation Add($input:QueueEnqueueReprocessTorrentsBatchInput!) { q:queue{ go:enqueueReprocessTorrentsBatch(input:$input) } }`
	purgeQuery   = `mutation Clean($input:QueuePurgeJobsInput!) { q:queue{ purgeJobs(input:$input) } }`
	jobsQuery    = `query Jobs($input:QueueJobsQueryInput!){ q:queue{ jobs(input:$input) {
    totalCount hasNextPage items { id status queue payload maxRetries createdAt ranAt }
    aggregations { status {value label count} queue {value count} }
 }}}`
	queueMetricQuery   = `{queue{metrics(input:{bucketDuration:minute,statuses:[pending]}){buckets{queue status count createdAtBucket ranAtBucket latency}}}}`
	torrentMetricQuery = `query Stats($input:TorrentMetricsQueryInput!){ torrent{metrics(input:$input){buckets{source updated bucket count}}}}`
)

func (d *jobsFixture) pendingJobs(t *testing.T) []model.Job {
	t.Helper()
	page, err := d.Jobs(t.Context(), model.JobQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}
func TestGraphQLQueueLifecycle(t *testing.T) {
	db := newJobsFixture(t)
	h := NewWithAuth(db, AuthConfig{Token: "admin", ReaderToken: "read"})
	call := func(query string, vars gqlMap) string { return compatGraphQL(t, h, query, vars, "admin", false) }
	opts := gqlMap{"scope": "i2p", "batchSize": 55, "chunkSize": 12, "contentTypes": []any{"movie", nil}, "classifierRematch": true, "classifierWorkflow": "sample", "apisDisabled": true, "localSearchDisabled": true}
	call(enqueueQuery, gqlMap{"input": opts})
	entries := db.pendingJobs(t)
	var got model.BatchOptions
	want := model.BatchOptions{Scope: "i2p", BatchSize: 55, ChunkSize: 12, ContentTypes: []string{"movie", ""}, ReprocessOptions: model.ReprocessOptions{
		ClassifierWorkflow: "sample", ClassifierRematch: true, APIsDisabled: true, LocalSearchDisabled: true}}
	if len(entries) != 1 || json.Unmarshal([]byte(entries[0].Payload), &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v (%+v)", entries, got)
	}
	call(`mutation {queue{enqueueReprocessTorrentsBatch}}`, nil)
	args := gqlMap{"limit": 1, "page": 1, "queues": []string{jobs.QueueName, "other"}, "statuses": []string{"pending", "failed"},
		"facets":  gqlMap{"queue": gqlMap{"filter": []string{jobs.QueueName}}, "status": gqlMap{"filter": []string{"pending"}}},
		"orderBy": []gqlMap{{"field": "priority", "descending": false}, {"field": "created_at", "descending": true}}}
	body := call(jobsQuery, gqlMap{"input": args})
	for _, part := range []string{`"totalCount":2`, `"hasNextPage":true`, `"label":"pending"`, `"ranAt":null`, `"id":"` + entries[0].ID + `"`} {
		if !strings.Contains(body, part) {
			t.Fatal(part, body)
		}
	}
	args["page"] = 2
	if body = call(jobsQuery, gqlMap{"input": args}); !strings.Contains(body, `"hasNextPage":false`) || strings.Contains(body, entries[0].ID) {
		t.Fatal(body)
	}
	args["statuses"] = []string{"processed"}
	if body = call(jobsQuery, gqlMap{"input": args}); !strings.Contains(body, `"totalCount":0`) {
		t.Fatal(body)
	}
	if body = call(queueMetricQuery, nil); !strings.Contains(body, `"latency":null`) || !strings.Contains(body, jobs.QueueName) {
		t.Fatal(body)
	}
	call(purgeQuery, gqlMap{"input": gqlMap{"statuses": []string{"processed"}}})
	if len(db.pendingJobs(t)) != 2 {
		t.Fatal("unexpected purge")
	}
	call(enqueueQuery, gqlMap{"input": gqlMap{"purge": true}})
	if len(db.pendingJobs(t)) != 1 {
		t.Fatal("purge then enqueue")
	}
	call(purgeQuery, gqlMap{"input": gqlMap{"queues": []string{jobs.QueueName}, "statuses": []string{"pending"}}})
	if len(db.pendingJobs(t)) != 0 {
		t.Fatal("filtered purge")
	}
	call(enqueueQuery, gqlMap{"input": gqlMap{}})
	call(purgeQuery, gqlMap{"input": gqlMap{}})
	if len(db.pendingJobs(t)) != 0 {
		t.Fatal("explicit purge all")
	}
}

type metricsFixture struct{ *jobsFixture }

func (d metricsFixture) QueueMetrics(_ context.Context, p model.MetricQuery) ([]model.QueueBucket, error) {
	n := 1250 * time.Millisecond
	return []model.QueueBucket{{Queue: jobs.QueueName, Status: "processed", CreatedAtBucket: p.StartTime, RanAtBucket: &p.EndTime, Count: 4, Latency: &n}}, nil
}
func TestGraphQLMetrics(t *testing.T) {
	db := metricsFixture{newJobsFixture(t)}
	h := NewWithAuth(db, AuthConfig{Token: "admin", ReaderToken: "read"})
	in := gqlMap{"scope": "public", "bucketDuration": "hour", "sources": []string{"dht"}, "startTime": "2026-06-11T13:00:00.000+08:00", "endTime": "2026-06-12T05:00:00Z"}
	body := compatGraphQL(t, h, torrentMetricQuery, gqlMap{"input": in}, "read", false)
	if !strings.Contains(body, `"bucket":"2026-06-11T05:00:00Z"`) || !strings.Contains(body, `"count":42`) || len(db.metrics) != 1 || len(db.metrics[0].Sources) != 1 || db.metrics[0].Sources[0] != "dht" || db.metrics[0].EndTime.Sub(db.metrics[0].StartTime) != 24*time.Hour {
		t.Fatal(body, db.metrics)
	}
	body = compatGraphQL(t, h, queueMetricQuery, nil, "admin", false)
	if !strings.Contains(body, `"latency":"PT1.25S"`) || strings.Contains(body, `"ranAtBucket":null`) {
		t.Fatal(body)
	}
	for _, raw := range []string{"bad", "2028-06-11T12:00:00Z", "2020-06-11T13:00:00Z"} {
		in["startTime"] = raw
		compatGraphQL(t, h, torrentMetricQuery, gqlMap{"input": in}, "read", true)
	}
	if len(db.metrics) != 1 {
		t.Fatal(db.metrics)
	}
}

func TestGraphQLAdministration(t *testing.T) {
	db := newJobsFixture(t)
	h := NewWithAuth(db, AuthConfig{Token: "admin", ReaderToken: "reader"})
	del := `mutation Delete($h:Hash20!){ t:torrent { remove:delete(infoHashes:[$h]) } }`
	vars := gqlMap{"h": hash1}
	reprocess := `mutation { torrent{ reprocess(input:{infoHashes:["` + hash1 + `"],classifierWorkflow:"sample",classifierRematch:true,localSearchDisabled:true,apisDisabled:true}) }}`
	for _, pair := range []struct{ mode, token string }{{"full", "reader"}, {"basic", "admin"}} {
		db.mode = pair.mode
		for _, tc := range []struct {
			query string
			vars  gqlMap
		}{{del, vars}, {reprocess, nil}, {queueMetricQuery, nil}, {jobsQuery, gqlMap{"input": gqlMap{}}}, {enqueueQuery, gqlMap{"input": gqlMap{}}}, {purgeQuery, gqlMap{"input": gqlMap{}}}} {
			compatGraphQL(t, h, tc.query, tc.vars, pair.token, true)
		}
		if len(db.changes) != 0 || len(db.queries) != 0 || len(db.pendingJobs(t)) != 0 {
			t.Fatal("unauthorized request reached backend")
		}
	}
	compatGraphQL(t, h, torrentMetricQuery, gqlMap{"input": gqlMap{"bucketDuration": "day"}}, "admin", true)
	if len(db.metrics) > 0 {
		t.Fatal("history exposed in basic mode")
	}
	db.mode = "full"
	compatGraphQL(t, h, reprocess, nil, "admin", false)
	if len(db.changes) != 1 || db.changes[0].Action != "reclassify" || !reflect.DeepEqual(db.changes[0].Reprocess,model.ReprocessOptions{ClassifierWorkflow: "sample", ClassifierRematch: true, APIsDisabled: true, LocalSearchDisabled: true}) {
		t.Fatal(db.changes)
	}
	compatGraphQL(t, h, del, vars, "admin", false)
	if len(db.changes) != 2 || db.changes[1].Action != "delete" || len(db.changes[1].IDs) != 1 || db.changes[1].IDs[0] != id {
		t.Fatal(db.changes)
	}
	for _, q := range []string{
		`mutation{ torrent{ delete(infoHashes:[]) }}`,
		`mutation{ torrent{ delete(infoHashes:["` + hash1 + `","` + strings.Repeat("e", 40) + `"]) }}`,
		`mutation{ torrent{ delete(infoHashes:["` + hash1 + `"]) } queue{ ...Clean } } fragment Clean on QueueMutation {clear:purgeJobs(input:{})}`,
	} {
		compatGraphQL(t, h, q, nil, "admin", true)
	}
	if len(db.changes) != 2 {
		t.Fatal(db.changes)
	}
}

func TestGraphQLQueueBadInput(t *testing.T) {
	db := newJobsFixture(t)
	h := New(db, "")
	compatGraphQL(t, h, enqueueQuery, gqlMap{"input": gqlMap{}}, "", false)
	for _, in := range []gqlMap{{"batchSize": -1}, {"batchSize": 501}, {"batchSize": 1.9}, {"chunkSize": 1000001}, {"scope": "all"}, {"purge": "no"}, {"purge": 1}, {"contentTypes": []string{"unknown"}}} {
		compatGraphQL(t, h, enqueueQuery, gqlMap{"input": in}, "", true)
	}
	for _, in := range []gqlMap{{"statuses": []string{}}, {"queues": []string{" "}}, {"statuses": nil}, {"queues": []string{}}, {"statuses": []string{"invalid"}}} {
		compatGraphQL(t, h, purgeQuery, gqlMap{"input": in}, "", true)
	}
	compatGraphQL(t, h, `mutation P($filter:[QueueJobStatus!]){ queue{purgeJobs(input:{statuses:$filter})} }`, nil, "", true)
	if len(db.pendingJobs(t)) != 1 {
		t.Fatal("bad requests changed the queue")
	}
}
