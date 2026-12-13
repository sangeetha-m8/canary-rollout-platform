package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Server wires handlers, fault injection and metrics together.
type Server struct {
	version   string
	faultRate float64
	latency   time.Duration
	rand      func() float64 // injectable so tests are deterministic
	store     *Store
	metrics   *Metrics
	ready     atomic.Bool
}

// NewServer builds a Server from config. rnd must return values in [0, 1).
func NewServer(cfg Config, rnd func() float64) *Server {
	s := &Server{
		version:   cfg.Version,
		faultRate: cfg.FaultRate,
		latency:   cfg.Latency,
		rand:      rnd,
		store:     NewStore(cfg.MaxOrders),
		metrics:   NewMetrics(cfg.Version),
	}
	s.ready.Store(true)
	return s
}

// SetReady toggles the readiness probe (used during graceful shutdown).
func (s *Server) SetReady(ready bool) { s.ready.Store(ready) }

// Routes returns the HTTP handler. Only /api routes are instrumented, so
// probes and scrapes don't dilute the error ratio the canary is judged on.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /version", s.handleVersion)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	mux.Handle("POST /api/v1/orders",
		s.instrument("/api/v1/orders", http.HandlerFunc(s.handleCreateOrder)))
	mux.Handle("GET /api/v1/orders/{id}",
		s.instrument("/api/v1/orders/{id}", http.HandlerFunc(s.handleGetOrder)))
	return mux
}

func (s *Server) instrument(route string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		rec.Header().Set("X-App-Version", s.version)

		if s.latency > 0 {
			time.Sleep(s.latency)
		}
		if s.faultRate > 0 && s.rand() < s.faultRate {
			s.metrics.IncInjectedFaults()
			writeError(rec, http.StatusInternalServerError, "injected fault")
		} else {
			next.ServeHTTP(rec, r)
		}
		s.metrics.ObserveRequest(r.Method, route, rec.status, time.Since(start))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.ResponseWriter.Write(b)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		writeError(w, http.StatusServiceUnavailable, "shutting down")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ready\n"))
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    s.version,
		"fault_rate": s.faultRate,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_ = s.metrics.Write(w)
}

type createOrderRequest struct {
	RestaurantID string   `json:"restaurant_id"`
	Items        []string `json:"items"`
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var req createOrderRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.RestaurantID) == "" || len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "restaurant_id and at least one item are required")
		return
	}

	order := s.store.Create(req.RestaurantID, req.Items)
	w.Header().Set("Location", "/api/v1/orders/"+order.ID)
	writeJSON(w, http.StatusCreated, order)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	order, ok := s.store.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "order not found")
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
