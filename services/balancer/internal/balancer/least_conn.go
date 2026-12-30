package balancer

import (
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"

	"github.com/Eastwesser/event-horizon/services/balancer/internal/metrics"
)

type Backend struct {
	URL         *url.URL
	ActiveConns int32
	Healthy     atomic.Bool // set by the health-check goroutine in app
	Proxy       *httputil.ReverseProxy
}

// LeastConnBalancer picks the healthy backend with the fewest active connections.
// The backends slice is fixed after NewLeastConnBalancer; only per-backend fields change.
type LeastConnBalancer struct {
	backends         []*Backend
	log              *slog.Logger
	totalActiveConns int32 // sum of backend ActiveConns; kept in sync on acquire/release
}

func NewLeastConnBalancer(urls []string, log *slog.Logger) *LeastConnBalancer {
	if log == nil {
		log = slog.Default()
	}
	backends := make([]*Backend, 0, len(urls))

	for _, rawURL := range urls {
		u, err := url.Parse(rawURL)
		if err != nil {
			log.Error("failed to parse backend URL", "url", rawURL, "err", err)
			continue
		}

		backend := &Backend{
			URL:   u,
			Proxy: httputil.NewSingleHostReverseProxy(u),
		}
		backend.Healthy.Store(true) // optimistic: assume healthy until first check fails

		b := backend // capture for closure
		b.Proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			log.Warn("proxy error", "backend", b.URL.Host, "method", r.Method, "path", r.URL.Path, "err", err)
			http.Error(w, "Backend error", http.StatusBadGateway)
		}

		backends = append(backends, backend)
	}

	return &LeastConnBalancer{
		backends: backends,
		log:      log,
	}
}

// Backends exposes the slice for the health-check goroutine.
func (lb *LeastConnBalancer) Backends() []*Backend {
	return lb.backends
}

// getLeastConnBackend picks the least-loaded healthy backend.
func (lb *LeastConnBalancer) getLeastConnBackend() *Backend {
	return lb.getLeastConnBackendExcluding(nil)
}

// getLeastConnBackendExcluding skips healthy=false and any backend already in `skip`.
// When several backends share the minimum ActiveConns, pick one at random (jitter)
// so sequential traffic is spread across the pool instead of always hitting the first.
func (lb *LeastConnBalancer) getLeastConnBackendExcluding(skip map[*Backend]struct{}) *Backend {
	if len(lb.backends) == 0 {
		return nil
	}

	candidates := make([]*Backend, 0, len(lb.backends))
	var minConns int32 = 2147483647 // MaxInt32

	for _, b := range lb.backends {
		if !b.Healthy.Load() {
			continue
		}
		if skip != nil {
			if _, ok := skip[b]; ok {
				continue
			}
		}
		conns := atomic.LoadInt32(&b.ActiveConns)
		switch {
		case conns < minConns:
			minConns = conns
			candidates = candidates[:0]
			candidates = append(candidates, b)
		case conns == minConns:
			candidates = append(candidates, b)
		}
	}

	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	return candidates[rand.IntN(len(candidates))]
}

// acquireConn increments per-backend and aggregate counters and refreshes Prometheus gauges.
func (lb *LeastConnBalancer) acquireConn(backend *Backend) int32 {
	perBackend := atomic.AddInt32(&backend.ActiveConns, 1)
	total := atomic.AddInt32(&lb.totalActiveConns, 1)
	host := backend.URL.Host
	metrics.BackendActiveConnections.WithLabelValues(host).Set(float64(perBackend))
	metrics.ActiveConnections.Set(float64(total))
	return perBackend
}

// releaseConn decrements counters and refreshes gauges (called from defer on each request).
func (lb *LeastConnBalancer) releaseConn(backend *Backend) int32 {
	perBackend := atomic.AddInt32(&backend.ActiveConns, -1)
	total := atomic.AddInt32(&lb.totalActiveConns, -1)
	host := backend.URL.Host
	metrics.BackendActiveConnections.WithLabelValues(host).Set(float64(perBackend))
	metrics.ActiveConnections.Set(float64(total))
	return perBackend
}

// HealthyBackends returns how many backends are currently healthy (for /ready).
func (lb *LeastConnBalancer) HealthyBackends() int {
	var n int
	for _, b := range lb.backends {
		if b.Healthy.Load() {
			n++
		}
	}
	return n
}

func (lb *LeastConnBalancer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	metrics.RequestsTotal.Inc()

	if err := readAndReplaceBody(r); err != nil {
		http.Error(w, "bad request body", http.StatusBadRequest)
		return
	}

	skip := make(map[*Backend]struct{})
	attempts := maxProxyAttempts
	if n := len(lb.backends); n > 0 && n < attempts {
		attempts = n
	}

	var lastBackend *Backend
	for attempt := 0; attempt < attempts; attempt++ {
		backend := lb.getLeastConnBackendExcluding(skip)
		if backend == nil {
			break
		}
		skip[backend] = struct{}{}
		lastBackend = backend

		req, err := cloneRequest(r)
		if err != nil {
			http.Error(w, "request clone failed", http.StatusInternalServerError)
			return
		}

		active := lb.acquireConn(backend)
		rec := newRecordedResponse()
		lb.log.Debug("proxying", "backend", backend.URL.Host, "method", req.Method, "path", req.URL.Path, "active", active, "attempt", attempt+1)
		backend.Proxy.ServeHTTP(rec, req)
		lb.releaseConn(backend)

		if !shouldRetryStatus(rec.Code) || attempt == attempts-1 {
			w.Header().Set("X-Balancer-Backend", backend.URL.Host)
			copyRecorder(w, rec.Result())
			return
		}
		lb.log.Warn("backend 5xx, retrying", "backend", backend.URL.Host, "status", rec.Code, "attempt", attempt+1)
	}

	w.Header().Set("Retry-After", "5")
	if lastBackend != nil {
		w.Header().Set("X-Balancer-Backend", lastBackend.URL.Host)
	}
	http.Error(w, "No available backends", http.StatusServiceUnavailable)
}