package balancer

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(nil, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestGetLeastConnBackend_PicksLowest(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-busy:8080",
		"http://gw-idle:8080",
		"http://gw-mid:8080",
	}, testLogger())
	if got := len(lb.backends); got != 3 {
		t.Fatalf("backends=%d want 3", got)
	}

	atomic.StoreInt32(&lb.backends[0].ActiveConns, 10)
	atomic.StoreInt32(&lb.backends[1].ActiveConns, 1)
	atomic.StoreInt32(&lb.backends[2].ActiveConns, 4)

	got := lb.getLeastConnBackend()
	if got == nil {
		t.Fatal("expected a backend")
	}
	if got.URL.Host != "gw-idle:8080" {
		t.Fatalf("host=%s want gw-idle:8080", got.URL.Host)
	}
}

func TestGetLeastConnBackend_Empty(t *testing.T) {
	lb := NewLeastConnBalancer(nil, testLogger())
	if b := lb.getLeastConnBackend(); b != nil {
		t.Fatalf("expected nil, got %v", b.URL)
	}
}

// TestGetLeastConnBackend_SkipsUnhealthy — все равны, но два помечены unhealthy.
func TestGetLeastConnBackend_SkipsUnhealthy(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-1:8080",
		"http://gw-2:8080",
		"http://gw-3:8080",
	}, testLogger())

	lb.backends[0].Healthy.Store(false)
	lb.backends[1].Healthy.Store(false)
	// только gw-3 healthy

	got := lb.getLeastConnBackend()
	if got == nil {
		t.Fatal("expected a backend")
	}
	if got.URL.Host != "gw-3:8080" {
		t.Fatalf("host=%s want gw-3:8080", got.URL.Host)
	}
}

// TestGetLeastConnBackend_AllUnhealthy — все unhealthy → nil.
func TestGetLeastConnBackend_AllUnhealthy(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-1:8080",
		"http://gw-2:8080",
	}, testLogger())

	lb.backends[0].Healthy.Store(false)
	lb.backends[1].Healthy.Store(false)

	if b := lb.getLeastConnBackend(); b != nil {
		t.Fatalf("expected nil, got %v", b.URL)
	}
}

// TestGetLeastConnBackend_Jitter — при равных ActiveConns выбирается не всегда первый.
func TestGetLeastConnBackend_Jitter(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-1:8080",
		"http://gw-2:8080",
		"http://gw-3:8080",
	}, testLogger())

	// все ActiveConns = 0, все Healthy
	seen := make(map[string]struct{})
	for i := 0; i < 100; i++ {
		b := lb.getLeastConnBackend()
		if b == nil {
			t.Fatal("expected a backend")
		}
		seen[b.URL.Host] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("jitter not working: only %d distinct backend(s) in 100 picks", len(seen))
	}
}

func sumBackendActiveConns(lb *LeastConnBalancer) int32 {
	var total int32
	for _, b := range lb.backends {
		total += atomic.LoadInt32(&b.ActiveConns)
	}
	return total
}

func TestTotalActiveConnsTracked(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-a:8080",
		"http://gw-b:8080",
	}, testLogger())

	lb.acquireConn(lb.backends[0])
	lb.acquireConn(lb.backends[0])
	lb.acquireConn(lb.backends[1])

	if got := atomic.LoadInt32(&lb.totalActiveConns); got != 3 {
		t.Fatalf("totalActiveConns=%d want 3", got)
	}
	if got := sumBackendActiveConns(lb); got != 3 {
		t.Fatalf("sum backends=%d want 3", got)
	}

	lb.releaseConn(lb.backends[0])
	if got := atomic.LoadInt32(&lb.totalActiveConns); got != 2 {
		t.Fatalf("totalActiveConns after release=%d want 2", got)
	}
	if got := sumBackendActiveConns(lb); got != 2 {
		t.Fatalf("sum backends after release=%d want 2", got)
	}
}

func TestHealthyBackends(t *testing.T) {
	lb := NewLeastConnBalancer([]string{
		"http://gw-1:8080",
		"http://gw-2:8080",
		"http://gw-3:8080",
	}, testLogger())

	if got := lb.HealthyBackends(); got != 3 {
		t.Fatalf("healthy=%d want 3", got)
	}
	lb.backends[1].Healthy.Store(false)
	if got := lb.HealthyBackends(); got != 2 {
		t.Fatalf("healthy=%d want 2", got)
	}
}

func TestServeHTTP_RetriesOn5xx(t *testing.T) {
	var hits atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(bad.Close)

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(good.Close)

	lb := NewLeastConnBalancer([]string{bad.URL, good.URL}, testLogger())
	// Bias selection toward the 502 backend first (least active conns).
	lb.acquireConn(lb.backends[1])
	t.Cleanup(func() { lb.releaseConn(lb.backends[1]) })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	lb.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 body=%q", rec.Code, rec.Body.String())
	}
	if hits.Load() < 2 {
		t.Fatalf("hits=%d want at least 2 (retry after 502)", hits.Load())
	}
}

func TestServeHTTP_RetriesOnProxyConnError(t *testing.T) {
	var hits atomic.Int32
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(good.Close)

	lb := NewLeastConnBalancer([]string{"http://127.0.0.1:1", good.URL}, testLogger())
	if len(lb.backends) != 2 {
		t.Fatalf("backends=%d want 2", len(lb.backends))
	}
	// Prefer the refused backend first (least active conns).
	lb.acquireConn(lb.backends[1])
	t.Cleanup(func() { lb.releaseConn(lb.backends[1]) })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	lb.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q want 200", rec.Code, rec.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("hits=%d want 1 on healthy backend after conn-error retry", hits.Load())
	}
	if got := rec.Header().Get("X-Balancer-Backend"); got == "127.0.0.1:1" {
		t.Fatalf("X-Balancer-Backend=%q want healthy backend host", got)
	}
}