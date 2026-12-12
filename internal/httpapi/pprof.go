package httpapi

import (
	"net/http"
	"net/http/pprof"
	"strconv"
	"strings"
)

// Only mount profiling on the authenticated admin listener. The public
// readiness and separate metrics listeners never use http.DefaultServeMux.
func (a api) profiling(mux *http.ServeMux) {
	mux.HandleFunc("GET /debug/pprof/", a.auth(func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r.Context()) {
			problem(w, 403, "仅管理员可用")
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/debug/pprof/")
		q := r.URL.Query()
		if q.Has("seconds") {
			seconds, err := strconv.Atoi(q.Get("seconds"))
			if err != nil || seconds <= 0 || seconds > 60 {
				problem(w, 400, "采样时长应在 1 到 60 秒之间")
				return
			}
		}
		switch name {
		case "cmdline":
			pprof.Cmdline(w, r)
		case "profile":
			pprof.Profile(w, r)
		case "symbol":
			pprof.Symbol(w, r)
		case "trace":
			pprof.Trace(w, r)
		case "delta_heap", "delta_block", "delta_mutex":
			if !q.Has("seconds") {
				q.Set("seconds", "1")
				r.URL.RawQuery = q.Encode()
			}
			pprof.Handler(strings.TrimPrefix(name, "delta_")).ServeHTTP(w, r)
		default:
			pprof.Index(w, r)
		}
	}))
}
