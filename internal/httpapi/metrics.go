package httpapi

import (
	"fmt"
	"net/http"
	"time"
)

func gauge(v bool) int {
	if v {
		return 1
	}
	return 0
}

func timestamp(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (a api) probes(mux *http.ServeMux) {
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		status, code := "up", http.StatusOK
		if !a.backend.Stats().DatabaseOK {
			status, code = "down", http.StatusServiceUnavailable
		}
		respond(w, code, map[string]any{"status": status, "details": map[string]any{"clickhouse": map[string]any{"status": status, "timestamp": time.Now().UTC()}}})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !a.backend.Stats().DatabaseOK {
			http.Error(w, "database unavailable", 503)
			return
		}
		_, _ = fmt.Fprintln(w, "ready")
	})
	mux.HandleFunc("GET /metrics", a.auth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		s := a.backend.Stats()
		emit := func(key, kind string, v any) {
			_, _ = fmt.Fprintf(w, "# TYPE magnetharvester_%s %s\nmagnetharvester_%s %v\n", key, kind, key, v)
		}
		emit("start_time_seconds", "gauge", timestamp(s.StartedAt))
		emit("clickhouse_up", "gauge", gauge(s.DatabaseOK))
		emit("crawler_enabled", "gauge", gauge(s.CrawlerEnabled))
		emit("i2p_enabled", "gauge", gauge(s.I2PEnabled))
		emit("discovered_total", "counter", s.Discovered)
		emit("cache_hits_total", "counter", s.CacheHits)
		emit("cache_entries", "gauge", s.Known)
		emit("pending", "gauge", s.Pending)
		emit("failed_total", "counter", s.Failed)
		emit("imported_total", "counter", s.Imported)
		emit("written_total", "counter", s.Written)
		emit("batches_total", "counter", s.Batches)
		emit("retries_total", "counter", s.Retries)
		emit("wal_bytes", "gauge", s.WALBytes)
		emit("buffered", "gauge", s.Buffered)
		emit("last_write_time_seconds", "gauge", timestamp(s.LastWrite))
	}))
}
