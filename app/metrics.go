package main

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strconv"
	"sync"
	"time"
)

// A deliberately tiny Prometheus text-format exporter (stdlib only). In a
// production service you'd use prometheus/client_golang; writing it by hand
// keeps the build dependency-free and makes the exposition format explicit.

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}

type requestKey struct {
	method, route, code string
}

type histogram struct {
	buckets []uint64 // cumulative counts per upper bound
	sum     float64
	count   uint64
}

// Metrics records request counts, latencies and injected faults.
type Metrics struct {
	mu        sync.Mutex
	version   string
	requests  map[requestKey]uint64
	durations map[string]*histogram // by route
	injected  uint64
}

// NewMetrics returns an empty registry; every series carries the version label.
func NewMetrics(version string) *Metrics {
	return &Metrics{
		version:   version,
		requests:  make(map[requestKey]uint64),
		durations: make(map[string]*histogram),
	}
}

// ObserveRequest records one finished API request.
func (m *Metrics) ObserveRequest(method, route string, status int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.requests[requestKey{method, route, strconv.Itoa(status)}]++

	h := m.durations[route]
	if h == nil {
		h = &histogram{buckets: make([]uint64, len(durationBuckets))}
		m.durations[route] = h
	}
	secs := d.Seconds()
	for i, upper := range durationBuckets {
		if secs <= upper {
			h.buckets[i]++
		}
	}
	h.sum += secs
	h.count++
}

// IncInjectedFaults counts a deliberately failed request.
func (m *Metrics) IncInjectedFaults() {
	m.mu.Lock()
	m.injected++
	m.mu.Unlock()
}

// Write renders all metrics in Prometheus text exposition format 0.0.4.
func (m *Metrics) Write(w io.Writer) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	bw := bufio.NewWriter(w)
	v := strconv.Quote(m.version)

	fmt.Fprintln(bw, "# HELP app_build_info Build information; always 1.")
	fmt.Fprintln(bw, "# TYPE app_build_info gauge")
	fmt.Fprintf(bw, "app_build_info{version=%s} 1\n", v)

	fmt.Fprintln(bw, "# HELP http_requests_total API requests by method, route and status code.")
	fmt.Fprintln(bw, "# TYPE http_requests_total counter")
	keys := make([]requestKey, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.route != b.route {
			return a.route < b.route
		}
		if a.method != b.method {
			return a.method < b.method
		}
		return a.code < b.code
	})
	for _, k := range keys {
		fmt.Fprintf(bw, "http_requests_total{method=%s,route=%s,code=%s,version=%s} %d\n",
			strconv.Quote(k.method), strconv.Quote(k.route), strconv.Quote(k.code), v, m.requests[k])
	}

	fmt.Fprintln(bw, "# HELP http_request_duration_seconds API request latency.")
	fmt.Fprintln(bw, "# TYPE http_request_duration_seconds histogram")
	routes := make([]string, 0, len(m.durations))
	for r := range m.durations {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, r := range routes {
		h := m.durations[r]
		rq := strconv.Quote(r)
		for i, upper := range durationBuckets {
			fmt.Fprintf(bw, "http_request_duration_seconds_bucket{route=%s,version=%s,le=%q} %d\n",
				rq, v, strconv.FormatFloat(upper, 'g', -1, 64), h.buckets[i])
		}
		fmt.Fprintf(bw, "http_request_duration_seconds_bucket{route=%s,version=%s,le=\"+Inf\"} %d\n", rq, v, h.count)
		fmt.Fprintf(bw, "http_request_duration_seconds_sum{route=%s,version=%s} %s\n",
			rq, v, strconv.FormatFloat(h.sum, 'g', -1, 64))
		fmt.Fprintf(bw, "http_request_duration_seconds_count{route=%s,version=%s} %d\n", rq, v, h.count)
	}

	fmt.Fprintln(bw, "# HELP faults_injected_total Requests failed on purpose by fault injection.")
	fmt.Fprintln(bw, "# TYPE faults_injected_total counter")
	fmt.Fprintf(bw, "faults_injected_total{version=%s} %d\n", v, m.injected)

	return bw.Flush()
}
