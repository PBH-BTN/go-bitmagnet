package model

import (
	"slices"
	"strings"
	"time"
)

func (q JobFilter) Valid() bool {
	if len(q.Queues) > 64 || len(q.Statuses) > 16 {
		return false
	}
	for _, v := range q.Queues {
		if strings.TrimSpace(v) == "" || len(v) > 128 {
			return false
		}
	}
	for _, v := range q.Statuses {
		if !slices.Contains([]string{"pending", "retry", "failed", "processed"}, v) {
			return false
		}
	}
	return true
}

func (q *BatchOptions) Normalize() error {
	if q.Scope == "" {
		q.Scope = "public"
	}
	if q.BatchSize == 0 {
		q.BatchSize = 100
	}
	if q.ChunkSize == 0 {
		q.ChunkSize = 10000
	}
	if q.Scope != "public" && q.Scope != "i2p" || q.BatchSize < 1 || q.BatchSize > 500 || q.ChunkSize < 1 || q.ChunkSize > 1000000 ||
		len(q.ContentTypes) > 32 || len(q.ClassifierWorkflow) > 128 || strings.TrimSpace(q.ClassifierWorkflow) != q.ClassifierWorkflow {
		return ErrInvalid
	}
	for _, v := range q.ContentTypes {
		if v != "" && !ValidContentType(v) {
			return ErrInvalid
		}
	}
	return nil
}

// Normalize bounds both SQL and the number of in-memory chart points.
func (q *MetricQuery) Normalize() (time.Duration, error) {
	if q.Scope == "" {
		q.Scope = "public"
	}
	if q.BucketDuration == "" {
		q.BucketDuration = "hour"
	}
	step := map[string]time.Duration{"minute": time.Minute, "hour": time.Hour, "day": 24 * time.Hour}[q.BucketDuration]
	if step == 0 || !q.Valid() || len(q.Sources) > 64 || (q.Scope != "public" && q.Scope != "i2p") {
		return 0, ErrInvalid
	}
	for _, v := range q.Sources {
		if v == "" || len(v) > 256 {
			return 0, ErrInvalid
		}
	}
	if q.EndTime.IsZero() {
		q.EndTime = time.Now().UTC()
	}
	if q.StartTime.IsZero() {
		q.StartTime = q.EndTime.Add(-24 * time.Hour)
	}
	q.StartTime, q.EndTime = q.StartTime.UTC(), q.EndTime.UTC()
	if q.StartTime.Year() < 1900 || q.EndTime.Year() > 2299 || q.StartTime.After(q.EndTime) || q.EndTime.Sub(q.StartTime) > 5000*step {
		return 0, ErrInvalid
	}
	return step, nil
}
