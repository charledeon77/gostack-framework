package http

import (
	"fmt"
	"log"
	"net"
	netHTTP "net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var (
	trustedProxiesMu         sync.RWMutex
	trustedProxies           = defaultLoopbackPrefixes()
	untrustedForwardWarnOnce sync.Once
)

func defaultLoopbackPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
	}
}

// SetTrustedProxies configures trusted proxy IP addresses or CIDR subnets (SEC-10).
func SetTrustedProxies(cidrs []string) error {
	var parsed []netip.Prefix
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			addr, err := netip.ParseAddr(c)
			if err != nil {
				return fmt.Errorf("throttle: invalid IP %q", c)
			}
			addr = addr.Unmap()
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			parsed = append(parsed, netip.PrefixFrom(addr, bits))
			continue
		}
		prefix, err := netip.ParsePrefix(c)
		if err != nil {
			return fmt.Errorf("throttle: invalid CIDR %q: %w", c, err)
		}
		parsed = append(parsed, prefix.Masked())
	}
	trustedProxiesMu.Lock()
	trustedProxies = parsed
	trustedProxiesMu.Unlock()
	return nil
}

// ResetTrustedProxies restores the default loopback trusted proxy list (for testing).
func ResetTrustedProxies() {
	trustedProxiesMu.Lock()
	trustedProxies = defaultLoopbackPrefixes()
	trustedProxiesMu.Unlock()
}

func parseRemoteAddr(remoteAddr string) (netip.Addr, string) {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		addr := ap.Addr().Unmap()
		return addr, addr.String()
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
		addr = addr.Unmap()
		return addr, addr.String()
	}
	return netip.Addr{}, host
}

func isTrustedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	trustedProxiesMu.RLock()
	defer trustedProxiesMu.RUnlock()
	for _, p := range trustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// clientIP resolves the target client IP address.
// Forwarding headers (X-Forwarded-For, X-Real-IP) are ONLY trusted when RemoteAddr matches a trusted proxy (SEC-10).
// X-Forwarded-For is walked from right to left, skipping trusted proxies and returning the first untrusted IP.
func clientIP(r *netHTTP.Request) string {
	remoteAddr, fallbackHost := parseRemoteAddr(r.RemoteAddr)

	if !isTrustedAddr(remoteAddr) {
		if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
			untrustedForwardWarnOnce.Do(func() {
				log.Printf("[Throttle] Warning: received X-Forwarded-For/X-Real-IP from untrusted RemoteAddr %q; ignoring forwarded headers (call http.SetTrustedProxies if behind a non-loopback proxy)", r.RemoteAddr)
			})
		}
		return fallbackHost
	}

	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			if candidate == "" {
				continue
			}
			addr, err := netip.ParseAddr(candidate)
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			if !isTrustedAddr(addr) {
				return addr.String()
			}
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, err := netip.ParseAddr(xri); err == nil {
			return addr.Unmap().String()
		}
	}

	return fallbackHost
}

type clientLimit struct {
	requests []time.Time
	lastSeen time.Time
}

// RateLimiter tracks client rate limits with automatic periodic eviction (SEC-10).
type RateLimiter struct {
	mu          sync.Mutex
	limit       int
	period      time.Duration
	clients     map[string]*clientLimit
	lastCleanup time.Time
}

// NewRateLimiter instantiates an explicit rate limiter instance.
func NewRateLimiter(limit int, period time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:       limit,
		period:      period,
		clients:     make(map[string]*clientLimit),
		lastCleanup: time.Now(),
	}
}

// ActiveBucketCount returns the current number of tracked client IP buckets (test hook for SEC-10).
func (rl *RateLimiter) ActiveBucketCount() int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return len(rl.clients)
}

// Sweep explicitly evicts client records whose requests have fully expired (test hook for SEC-10).
func (rl *RateLimiter) Sweep() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-rl.period)
	for k, v := range rl.clients {
		if v.lastSeen.Before(cutoff) {
			delete(rl.clients, k)
		}
	}
	rl.lastCleanup = now
}

// Middleware returns the GoStack Middleware wrapping this rate limiter.
func (rl *RateLimiter) Middleware() Middleware {
	return func(ctx *Context, next NextHandler) error {
		ip := clientIP(ctx.Request)

		rl.mu.Lock()
		now := time.Now()

		// Periodic TTL eviction: clean up inactive client records every 2 * period
		if now.Sub(rl.lastCleanup) > 2*rl.period {
			cutoffCleanup := now.Add(-rl.period)
			for k, v := range rl.clients {
				if v.lastSeen.Before(cutoffCleanup) {
					delete(rl.clients, k)
				}
			}
			rl.lastCleanup = now
		}

		client, exists := rl.clients[ip]
		if !exists {
			client = &clientLimit{requests: make([]time.Time, 0), lastSeen: now}
			rl.clients[ip] = client
		}
		client.lastSeen = now

		cutoff := now.Add(-rl.period)
		var active []time.Time
		for _, t := range client.requests {
			if t.After(cutoff) {
				active = append(active, t)
			}
		}

		if len(active) >= rl.limit {
			// Calculate remaining time until oldest request exits the sliding window (SEC-10)
			remaining := active[0].Add(rl.period).Sub(now)
			retrySeconds := int(remaining.Seconds()) + 1
			if retrySeconds <= 0 {
				retrySeconds = 1
			}
			rl.mu.Unlock()
			ctx.Writer.Header().Set("Retry-After", fmt.Sprintf("%d", retrySeconds))
			ctx.Writer.WriteHeader(netHTTP.StatusTooManyRequests)
			if _, err := ctx.Writer.Write([]byte("429 Too Many Requests: Rate limit exceeded")); err != nil {
				log.Printf("[Throttle] write error: %v", err)
			}
			return nil
		}

		client.requests = append(active, now)
		rl.mu.Unlock()

		return next(ctx)
	}
}

// Throttle provisions a middleware layer implementing a thread-safe sliding window rate-limiting algorithm
// equipped with automatic periodic eviction to prevent memory accumulation over time.
func Throttle(limit int, period time.Duration) Middleware {
	return NewRateLimiter(limit, period).Middleware()
}
