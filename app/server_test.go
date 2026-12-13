package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fixedRand always returns 0.5, so FAULT_RATE 1.0 always fails and 0 never does.
func fixedRand() float64 { return 0.5 }

func newTestServer(faultRate float64) *Server {
	return NewServer(Config{Version: "test", FaultRate: faultRate, MaxOrders: 100}, fixedRand)
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthAndReadiness(t *testing.T) {
	s := newTestServer(0)
	h := s.Routes()

	if rec := do(t, h, "GET", "/healthz", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz: got %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/readyz", ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz: got %d", rec.Code)
	}
	s.SetReady(false)
	if rec := do(t, h, "GET", "/readyz", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz while draining: got %d, want 503", rec.Code)
	}
}

func TestCreateAndGetOrder(t *testing.T) {
	h := newTestServer(0).Routes()

	rec := do(t, h, "POST", "/api/v1/orders", `{"restaurant_id":"r1","items":["pad thai","spring rolls"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: got %d, body %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("X-App-Version"); got != "test" {
		t.Errorf("X-App-Version = %q, want test", got)
	}
	var created Order
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Status != "placed" || len(created.Items) != 2 {
		t.Fatalf("unexpected order: %+v", created)
	}
	if loc := rec.Header().Get("Location"); loc != "/api/v1/orders/"+created.ID {
		t.Errorf("Location = %q", loc)
	}

	rec = do(t, h, "GET", "/api/v1/orders/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get: got %d", rec.Code)
	}
	var fetched Order
	if err := json.Unmarshal(rec.Body.Bytes(), &fetched); err != nil {
		t.Fatal(err)
	}
	if fetched.ID != created.ID || fetched.RestaurantID != "r1" {
		t.Fatalf("fetched %+v, want %+v", fetched, created)
	}
}

func TestGetUnknownOrder(t *testing.T) {
	h := newTestServer(0).Routes()
	if rec := do(t, h, "GET", "/api/v1/orders/ord_999999", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("got %d, want 404", rec.Code)
	}
}

func TestCreateOrderValidation(t *testing.T) {
	h := newTestServer(0).Routes()
	cases := map[string]string{
		"malformed JSON": `{"restaurant_id":`,
		"no items":       `{"restaurant_id":"r1","items":[]}`,
		"no restaurant":  `{"restaurant_id":"  ","items":["x"]}`,
		"unknown field":  `{"restaurant_id":"r1","items":["x"],"tip":5}`,
		"empty body":     ``,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if rec := do(t, h, "POST", "/api/v1/orders", body); rec.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400 (body %s)", rec.Code, rec.Body)
			}
		})
	}
}

func TestFaultInjectionIsCountedAsServerError(t *testing.T) {
	s := newTestServer(1.0)
	h := s.Routes()

	rec := do(t, h, "POST", "/api/v1/orders", `{"restaurant_id":"r1","items":["x"]}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("got %d, want 500", rec.Code)
	}
	// Probes must never be affected by fault injection.
	if rec := do(t, h, "GET", "/healthz", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz affected by fault injection: %d", rec.Code)
	}

	metrics := do(t, h, "GET", "/metrics", "").Body.String()
	for _, want := range []string{
		`http_requests_total{method="POST",route="/api/v1/orders",code="500",version="test"} 1`,
		`faults_injected_total{version="test"} 1`,
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics missing %q\n%s", want, metrics)
		}
	}
}

func TestMetricsOnlyCountAPIRoutes(t *testing.T) {
	h := newTestServer(0).Routes()
	do(t, h, "GET", "/healthz", "")
	do(t, h, "POST", "/api/v1/orders", `{"restaurant_id":"r1","items":["x"]}`)
	do(t, h, "GET", "/api/v1/orders/nope", "")

	metrics := do(t, h, "GET", "/metrics", "").Body.String()
	for _, want := range []string{
		`app_build_info{version="test"} 1`,
		`http_requests_total{method="POST",route="/api/v1/orders",code="201",version="test"} 1`,
		`http_requests_total{method="GET",route="/api/v1/orders/{id}",code="404",version="test"} 1`,
		`http_request_duration_seconds_count{route="/api/v1/orders",version="test"} 1`,
		`http_request_duration_seconds_bucket{route="/api/v1/orders",version="test",le="+Inf"} 1`,
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics missing %q\n%s", want, metrics)
		}
	}
	if strings.Contains(metrics, "/healthz") {
		t.Errorf("probe traffic leaked into request metrics:\n%s", metrics)
	}
}

func TestStoreEvictsOldestOrders(t *testing.T) {
	s := NewStore(2)
	first := s.Create("r1", []string{"a"})
	s.Create("r1", []string{"b"})
	third := s.Create("r1", []string{"c"})

	if _, ok := s.Get(first.ID); ok {
		t.Error("oldest order should have been evicted")
	}
	if _, ok := s.Get(third.ID); !ok {
		t.Error("newest order should be present")
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	cfg, err := loadConfig(env(map[string]string{
		"PORT": "9090", "APP_VERSION": "v7", "FAULT_RATE": "0.25", "EXTRA_LATENCY_MS": "40",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":9090" || cfg.Version != "v7" || cfg.FaultRate != 0.25 || cfg.Latency.Milliseconds() != 40 {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	for _, bad := range []map[string]string{
		{"FAULT_RATE": "1.5"},
		{"FAULT_RATE": "-0.1"},
		{"FAULT_RATE": "lots"},
		{"EXTRA_LATENCY_MS": "-5"},
	} {
		if _, err := loadConfig(env(bad)); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}
