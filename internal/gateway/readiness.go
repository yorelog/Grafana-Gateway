package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Readiness tracks whether Grafana is ready.
// While it is not, the gateway does not forward requests upstream but serves the
// "starting" page instead, so users never see low-level errors such as
// "dial tcp 127.0.0.1:3000: connect: connection refused".
type Readiness struct {
	mu        sync.RWMutex
	ready     bool
	lastErr   string
	startedAt time.Time
	upstream  string
	log       *slog.Logger
}

func NewReadiness(upstream string) *Readiness {
	return &Readiness{
		startedAt: time.Now(),
		upstream:  upstream,
		log:       slog.Default(),
	}
}

func (r *Readiness) Ready() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.ready
}

// MarkReady records that the upstream is reachable.
func (r *Readiness) MarkReady() {
	r.mu.Lock()
	wasReady := r.ready
	r.ready = true
	r.lastErr = ""
	r.mu.Unlock()
	if !wasReady {
		r.log.Info("grafana 已就绪", "after", time.Since(r.startedAt).Round(time.Millisecond).String())
	}
}

// Snapshot returns the state exposed by /api/status.
func (r *Readiness) Snapshot() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return map[string]any{
		"ready":     r.ready,
		"waitedMs":  time.Since(r.startedAt).Milliseconds(),
		"lastError": r.lastErr,
		"upstream":  r.upstream,
	}
}

// Poll probes the Grafana health endpoint and returns once it is ready; while
// it is not, it probes once per interval.
// warnAfter only affects logging (it emits a single hint when the first startup
// migrates slowly) and never blocks serving.
func (r *Readiness) Poll(ctx context.Context, interval, warnAfter time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	client := &http.Client{Timeout: 3 * time.Second}
	healthURL := r.upstream + "/api/health"
	warned := false

	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err == nil {
			if resp, doErr := client.Do(req); doErr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					r.MarkReady()
					return
				}
			}
		}

		if !warned && warnAfter > 0 && time.Since(r.startedAt) > warnAfter {
			r.log.Warn("grafana 尚未就绪，期间访问会看到启动页", "upstream", r.upstream, "waited", time.Since(r.startedAt).Round(time.Second).String())
			warned = true
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// withReadiness blocks requests until Grafana is ready: page navigations get the
// starting page (which refreshes itself), API calls get a 503 JSON body.
// Routes under /__bfe are exempt so the status endpoint, the setup page and the
// team-invites script stays reachable.
func (s *Server) withReadiness(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.ready == nil || s.ready.Ready() || isOwnPath(r.URL.Path, s.base) {
			next.ServeHTTP(w, r)
			return
		}
		snap := s.ready.Snapshot()
		if wantsHTML(r) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = startingPage.Execute(w, map[string]any{
				"Waited":   time.Duration(toInt64(snap["waitedMs"])) * time.Millisecond,
				"Upstream": snap["upstream"],
			})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":    "grafana_starting",
			"message":  "Grafana 正在启动，请稍后重试",
			"retryIn":  3,
			"upstream": snap["upstream"],
		})
	})
}

func isOwnPath(path, base string) bool {
	return base != "" && (path == base || len(path) > len(base) && path[:len(base)+1] == base+"/")
}

func wantsHTML(r *http.Request) bool {
	a := r.Header.Get("Accept")
	return len(a) == 0 || (len(a) > 0 && contains(a, "text/html"))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}
