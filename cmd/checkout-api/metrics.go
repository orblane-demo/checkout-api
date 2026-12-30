package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

type reqKey struct {
	method      string
	route       string
	statusClass string
}

type histEntry struct {
	counts []uint64
	sum    float64
	count  uint64
}

type metricsRegistry struct {
	service   string
	release   string
	mu        sync.Mutex
	requests  map[reqKey]uint64
	durations map[string]*histEntry
}

func newMetricsRegistry(service, release string) *metricsRegistry {
	return &metricsRegistry{
		service:   service,
		release:   normalizeRelease(release),
		requests:  make(map[reqKey]uint64),
		durations: make(map[string]*histEntry),
	}
}

func normalizeRelease(raw string) string {
	if !isValidSKU(raw) {
		return "dev"
	}
	return raw
}

func normalizeMethod(method string) string {
	if method == http.MethodGet || method == http.MethodPost {
		return method
	}
	return "OTHER"
}

func statusClass(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 300 && code < 400:
		return "3xx"
	case code >= 400 && code < 500:
		return "4xx"
	case code >= 500 && code < 600:
		return "5xx"
	default:
		return "other"
	}
}

func matchRoute(method, path string) string {
	if method == http.MethodGet && path == "/healthz" {
		return "/healthz"
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/orders/") && !strings.Contains(path[len("/orders/"):], "/") {
		return "/orders/{id}"
	}
	if method == http.MethodPost && path == "/v1/checkout/orders" {
		return "/v1/checkout/orders"
	}
	return "unmatched"
}

func (m *metricsRegistry) observe(method, route string, code int, durationSeconds float64) {
	key := reqKey{
		method:      normalizeMethod(method),
		route:       route,
		statusClass: statusClass(code),
	}
	if durationSeconds < 0 {
		durationSeconds = 0
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[key]++
	h := m.durations[route]
	if h == nil {
		h = &histEntry{counts: make([]uint64, len(durationBuckets))}
		m.durations[route] = h
	}
	for i, b := range durationBuckets {
		if durationSeconds <= b {
			h.counts[i]++
		}
	}
	h.sum += durationSeconds
	h.count++
}

func (m *metricsRegistry) render() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "# HELP shop_build_info Build and release metadata for this service.\n")
	fmt.Fprintf(&b, "# TYPE shop_build_info gauge\n")
	fmt.Fprintf(&b, "shop_build_info{service=%q,release=%q} 1\n", m.service, m.release)
	fmt.Fprintf(&b, "# HELP shop_http_requests_total Total HTTP requests by route pattern and status class.\n")
	fmt.Fprintf(&b, "# TYPE shop_http_requests_total counter\n")

	keys := make([]reqKey, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		if keys[i].method != keys[j].method {
			return keys[i].method < keys[j].method
		}
		return keys[i].statusClass < keys[j].statusClass
	})
	for _, k := range keys {
		fmt.Fprintf(&b, "shop_http_requests_total{service=%q,method=%q,route=%q,status_class=%q} %d\n",
			m.service, k.method, k.route, k.statusClass, m.requests[k])
	}

	fmt.Fprintf(&b, "# HELP shop_http_request_duration_seconds HTTP request latency in seconds.\n")
	fmt.Fprintf(&b, "# TYPE shop_http_request_duration_seconds histogram\n")
	routes := make([]string, 0, len(m.durations))
	for r := range m.durations {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, r := range routes {
		h := m.durations[r]
		for i, bound := range durationBuckets {
			fmt.Fprintf(&b, "shop_http_request_duration_seconds_bucket{service=%q,route=%q,le=\"%g\"} %d\n",
				m.service, r, bound, h.counts[i])
		}
		fmt.Fprintf(&b, "shop_http_request_duration_seconds_bucket{service=%q,route=%q,le=\"+Inf\"} %d\n",
			m.service, r, h.count)
		fmt.Fprintf(&b, "shop_http_request_duration_seconds_sum{service=%q,route=%q} %.6f\n",
			m.service, r, h.sum)
		fmt.Fprintf(&b, "shop_http_request_duration_seconds_count{service=%q,route=%q} %d\n",
			m.service, r, h.count)
	}

	return b.String()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (m *metricsRegistry) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := matchRoute(r.Method, r.URL.Path)
		m.observe(r.Method, route, rec.status, time.Since(started).Seconds())
	})
}

func newMetricsMux(m *metricsRegistry) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(m.render()))
	})
	return mux
}
