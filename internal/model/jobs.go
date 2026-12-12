package model

import (
	"context"
	"time"
)

// Jobs is the backend shared by the HTTP and GraphQL adapters.
type Jobs interface {
	Jobs(context.Context, JobQuery) (JobPage, error)
	Enqueue(context.Context, BatchOptions) (Job, error)
	PurgeJobs(context.Context, JobFilter) (int, error)
	QueueMetrics(context.Context, MetricQuery) ([]QueueBucket, error)
	TorrentMetrics(context.Context, MetricQuery) ([]TorrentBucket, error)
}

type ReprocessOptions struct {
	ClassifierFlags     map[string]any `json:"classifier_flags,omitempty"`
	ClassifierWorkflow  string         `json:"classifier_workflow,omitempty"`
	ClassifierRematch   bool           `json:"classifier_rematch,omitempty"`
	APIsDisabled        bool           `json:"apis_disabled,omitempty"`
	LocalSearchDisabled bool           `json:"local_search_disabled,omitempty"`
}
type BatchOptions struct {
	ReprocessOptions
	Scope        string   `json:"scope"`
	Purge        bool     `json:"purge,omitempty"`
	BatchSize    int      `json:"batch_size"`
	ChunkSize    int      `json:"chunk_size"`
	ContentTypes []string `json:"content_types,omitempty"`
	Orphans      bool     `json:"orphans,omitempty"`
}
type JobFilter struct {
	Queues   []string `json:"queues"`
	Statuses []string `json:"statuses"`
}
type JobQuery struct {
	JobFilter
	Limit, Offset int
	OrderBy       []JobOrder
}
type JobOrder struct {
	Field      string
	Descending bool
}
type Job struct {
	ID         string     `json:"id"`
	Queue      string     `json:"queue"`
	Status     string     `json:"status"`
	Payload    string     `json:"payload"`
	Priority   int        `json:"priority"`
	Retries    int        `json:"retries"`
	MaxRetries int        `json:"max_retries"`
	RunAfter   time.Time  `json:"run_after"`
	RanAt      *time.Time `json:"ran_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Error      string     `json:"error,omitempty"`
	Processed  int        `json:"processed"`
	Running    bool       `json:"running"`
}
type JobPage struct {
	Items   []Job               `json:"items"`
	Total   int                 `json:"total"`
	HasMore bool                `json:"has_more"`
	Facets  map[string][]Bucket `json:"facets"`
}
type MetricQuery struct {
	JobFilter
	Scope              string
	Sources            []string
	BucketDuration     string
	StartTime, EndTime time.Time
}
type TorrentBucket struct {
	Source  string    `json:"source"`
	Bucket  time.Time `json:"bucket"`
	Updated bool      `json:"updated"`
	Count   uint64    `json:"count"`
}
type QueueBucket struct {
	Queue           string         `json:"queue"`
	Status          string         `json:"status"`
	CreatedAtBucket time.Time      `json:"created_at_bucket"`
	RanAtBucket     *time.Time     `json:"ran_at_bucket,omitempty"`
	Count           uint64         `json:"count"`
	Latency         *time.Duration `json:"latency,omitempty"`
}
