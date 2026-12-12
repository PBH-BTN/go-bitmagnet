package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"magnetharvester/internal/model"
)

func splitFilters(q url.Values, key string) []string {
	if !q.Has(key) {
		return nil
	}
	return strings.Split(strings.Join(q[key], ","), ",")
}
func jobArgs(q url.Values) (model.JobQuery, error) {
	p := model.JobQuery{JobFilter: model.JobFilter{Queues: splitFilters(q, "queues"), Statuses: splitFilters(q, "statuses")}}
	var err error
	if q.Has("offset") {
		p.Offset, err = strconv.Atoi(q.Get("offset"))
		if err != nil || p.Offset < 0 || p.Offset > 100000 {
			return p, model.ErrInvalid
		}
	}
	if q.Has("limit") {
		p.Limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || p.Limit <= 0 || p.Limit > 100 {
			return p, model.ErrInvalid
		}
	}
	field := q.Get("sort")
	if field == "" {
		field = "created_at"
	}
	desc := true
	if q.Has("descending") {
		desc, err = strconv.ParseBool(q.Get("descending"))
		if err != nil {
			return p, model.ErrInvalid
		}
	}
	p.OrderBy = []model.JobOrder{{Field: field, Descending: desc}}
	return p, nil
}
func metricArgs(q url.Values) (model.MetricQuery, error) {
	p := model.MetricQuery{JobFilter: model.JobFilter{Queues: splitFilters(q, "queues"), Statuses: splitFilters(q, "statuses")}, Scope: q.Get("scope"), Sources: splitFilters(q, "sources"), BucketDuration: q.Get("bucket_duration")}
	for key, dst := range map[string]*time.Time{"start_time": &p.StartTime, "end_time": &p.EndTime} {
		if !q.Has(key) {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, q.Get(key))
		if err != nil {
			return p, model.ErrInvalid
		}
		*dst = t
	}
	_, err := p.Normalize()
	return p, err
}

func jobInput[T any](w http.ResponseWriter, r *http.Request) (*T, error) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	var body *T
	if d.Decode(&body) != nil || body == nil || d.Decode(new(any)) != io.EOF {
		return nil, model.ErrInvalid
	}
	return body, nil
}

func (a api) jobAPI(w http.ResponseWriter, r *http.Request) {
	if a.backend.Stats().Mode == "basic" || r.URL.Path != "/api/metrics/torrents" && !isAdmin(r.Context()) {
		problem(w, 403, "当前模式或角色无权访问此功能")
		return
	}
	svc, ok := a.backend.(model.Jobs)
	if !ok {
		problem(w, 501, "未配置任务服务")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var result any
	var err error
	status := http.StatusOK
	switch r.URL.Path {
	case "/api/jobs":
		var p model.JobQuery
		p, err = jobArgs(r.URL.Query())
		if err == nil {
			result, err = svc.Jobs(ctx, p)
		}
	case "/api/jobs/reprocess":
		var p *model.BatchOptions
		p, err = jobInput[model.BatchOptions](w, r)
		if err == nil {
			if !a.backend.Stats().ProcessorEnabled {
				problem(w, 409, "当前实例未启用任务处理器")
				return
			}
			result, err = svc.Enqueue(ctx, *p)
			status = http.StatusAccepted
		}
	case "/api/jobs/purge":
		var p *model.JobFilter
		p, err = jobInput[model.JobFilter](w, r)
		if err == nil {
			var n int
			n, err = svc.PurgeJobs(ctx, *p)
			result = map[string]int{"purged": n}
		}
	case "/api/metrics/torrents", "/api/metrics/queue":
		var q model.MetricQuery
		q, err = metricArgs(r.URL.Query())
		if err == nil {
			var buckets any
			if r.URL.Path == "/api/metrics/queue" {
				buckets, err = svc.QueueMetrics(ctx, q)
			} else {
				buckets, err = svc.TorrentMetrics(ctx, q)
			}
			result = map[string]any{"buckets": buckets}
		}
	}
	switch {
	case errors.Is(err, model.ErrInvalid):
		problem(w, 400, "请检查筛选条件、时间范围、工作流或批量参数")
	case errors.Is(err, model.ErrBusy):
		problem(w, 429, "任务队列已满")
	case err != nil:
		problem(w, 503, "请求未完成，请稍后刷新")
	default:
		respond(w, status, result)
	}
}
