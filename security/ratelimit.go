package security

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// RateLimitConfig configures a memory-bounded per-client token-bucket limiter.
type RateLimitConfig struct {
	// RequestsPerSecond is the steady token refill rate per client key.
	RequestsPerSecond float64
	// Burst is the maximum short burst permitted above steady rate.
	Burst int
	// MaxClients caps tracked buckets so IP-spoofing floods cannot OOM memory
	// (default: 10,000).
	MaxClients int
	// IdleTTL evicts stale client buckets after this duration (default: 10m).
	IdleTTL time.Duration
	// TrustedProxies lists proxy CIDRs or IPs (e.g. "10.0.0.0/8", "127.0.0.1")
	// permitted to supply X-Forwarded-For. Empty disables X-Forwarded-For trust.
	TrustedProxies []string
	// KeyFunc optionally overrides how requests are keyed (defaults to ClientIP).
	KeyFunc func(r *http.Request) string
	// Clock optionally overrides time.Now for deterministic tests.
	Clock func() time.Time
}

type bucket struct {
	tokens   float64
	lastSeen time.Time
}

// RateLimiter enforces per-key token-bucket rate limits with bounded memory.
type RateLimiter struct {
	mu         sync.Mutex
	rate       float64
	burst      float64
	maxClients int
	idleTTL    time.Duration
	trusted    []netip.Prefix
	keyFn      func(*http.Request) string
	now        func() time.Time
	buckets    map[string]*bucket
}

// NewRateLimiter constructs a RateLimiter with safe defaults.
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	if cfg.RequestsPerSecond <= 0 {
		cfg.RequestsPerSecond = 20
	}
	if cfg.Burst <= 0 {
		cfg.Burst = int(math.Ceil(cfg.RequestsPerSecond * 2))
	}
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = 10000
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}

	var prefixes []netip.Prefix
	for _, entry := range cfg.TrustedProxies {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if p, err := netip.ParsePrefix(entry); err == nil {
			prefixes = append(prefixes, p)
			continue
		}
		if addr, err := netip.ParseAddr(entry); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}

	rl := &RateLimiter{
		rate:       cfg.RequestsPerSecond,
		burst:      float64(cfg.Burst),
		maxClients: cfg.MaxClients,
		idleTTL:    cfg.IdleTTL,
		trusted:    prefixes,
		keyFn:      cfg.KeyFunc,
		now:        cfg.Clock,
		buckets:    make(map[string]*bucket),
	}
	return rl
}

// ClientIP extracts the caller IP safely. X-Forwarded-For is ONLY honored when
// r.RemoteAddr matches one of the configured TrustedProxies.
func (rl *RateLimiter) ClientIP(r *http.Request) string {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = h
	}
	if len(rl.trusted) > 0 {
		if addr, err := netip.ParseAddr(host); err == nil && rl.isTrusted(addr) {
			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				first, _, _ := strings.Cut(xff, ",")
				first = strings.TrimSpace(first)
				if parsed, err := netip.ParseAddr(first); err == nil {
					return parsed.String()
				}
			}
		}
	}
	return host
}

func (rl *RateLimiter) isTrusted(addr netip.Addr) bool {
	for _, p := range rl.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Allow consumes one token for key and reports whether the request may proceed
// plus a suggested Retry-After duration in whole seconds when rejected.
func (rl *RateLimiter) Allow(key string) (bool, int) {
	now := rl.now()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) >= rl.maxClients {
			rl.evictLocked(now)
		}
		b = &bucket{tokens: rl.burst, lastSeen: now}
		rl.buckets[key] = b
	} else {
		elapsed := now.Sub(b.lastSeen).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(rl.burst, b.tokens+elapsed*rl.rate)
		}
		b.lastSeen = now
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}

	needed := (1.0 - b.tokens) / rl.rate
	retrySec := int(math.Ceil(needed))
	if retrySec < 1 {
		retrySec = 1
	}
	return false, retrySec
}

func (rl *RateLimiter) evictLocked(now time.Time) {
	// First drop idle buckets.
	for k, b := range rl.buckets {
		if now.Sub(b.lastSeen) > rl.idleTTL {
			delete(rl.buckets, k)
		}
	}
	if len(rl.buckets) < rl.maxClients {
		return
	}
	// If still full, evict the single oldest entry.
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, b := range rl.buckets {
		if first || b.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastSeen
			first = false
		}
	}
	if oldestKey != "" {
		delete(rl.buckets, oldestKey)
	}
}

// TrackedClients reports the current number of active client buckets.
func (rl *RateLimiter) TrackedClients() int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return len(rl.buckets)
}

// Middleware rejects requests exceeding the client's rate limit with HTTP 429
// Too Many Requests and a Retry-After header.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := ""
		if rl.keyFn != nil {
			key = rl.keyFn(r)
		}
		if key == "" {
			key = rl.ClientIP(r)
		}
		allowed, retryAfter := rl.Allow(key)
		if !allowed {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
