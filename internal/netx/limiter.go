package netx

import (
	"context"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"legado-tui/internal/retrypolicy"
)

// LimiterPolicy controls the shared per-host pacing. MinInterval is the base
// spacing between requests; errors add an adaptive extra delay and, when the
// server supplies Retry-After, a cooldown capped by MaxCooldown.
type LimiterPolicy struct {
	MinInterval time.Duration
	Jitter      float64
	MaxCooldown time.Duration
	MaxExtra    time.Duration
}

const (
	defaultLimiterMaxCooldown = 60 * time.Second
	defaultLimiterMaxExtra    = 5 * time.Second
)

type limiterHost struct {
	next     time.Time
	cooldown time.Time
	extra    time.Duration
	failures int
	lastSeen time.Time
}

// Limiter is a process-wide adaptive per-host throttle. A single instance is
// shared by search, browsing and download jobs so they cooperate instead of
// hitting the same site independently.
type Limiter struct {
	mu     sync.Mutex
	hosts  map[string]*limiterHost
	policy LimiterPolicy
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
}

func NewLimiter(policy LimiterPolicy) *Limiter {
	return &Limiter{
		hosts:  map[string]*limiterHost{},
		policy: normalizeLimiterPolicy(policy),
		now:    time.Now,
		sleep:  retrypolicy.Sleep,
	}
}

func normalizeLimiterPolicy(policy LimiterPolicy) LimiterPolicy {
	if policy.MinInterval < 0 {
		policy.MinInterval = 0
	}
	if policy.Jitter < 0 {
		policy.Jitter = 0
	}
	if policy.Jitter > 1 {
		policy.Jitter = 1
	}
	if policy.MaxCooldown <= 0 {
		policy.MaxCooldown = defaultLimiterMaxCooldown
	}
	if policy.MaxExtra <= 0 {
		policy.MaxExtra = defaultLimiterMaxExtra
	}
	return policy
}

func (l *Limiter) SetPolicy(policy LimiterPolicy) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.policy = normalizeLimiterPolicy(policy)
	l.mu.Unlock()
}

func (l *Limiter) Policy() LimiterPolicy {
	if l == nil {
		return LimiterPolicy{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.policy
}

func hostFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Host))
	return host
}

func (l *Limiter) hostLocked(host string, now time.Time) *limiterHost {
	if len(l.hosts) > 1024 {
		cutoff := now.Add(-10 * time.Minute)
		for key, state := range l.hosts {
			if state.lastSeen.Before(cutoff) && !state.cooldown.After(now) && !state.next.After(now) {
				delete(l.hosts, key)
			}
		}
	}
	state, ok := l.hosts[host]
	if !ok {
		state = &limiterHost{}
		l.hosts[host] = state
	}
	state.lastSeen = now
	return state
}

func (l *Limiter) intervalLocked(state *limiterHost) time.Duration {
	interval := l.policy.MinInterval + state.extra
	if interval <= 0 {
		return 0
	}
	if l.policy.Jitter > 0 {
		factor := 1 + l.policy.Jitter*(rand.Float64()*2-1)
		if factor < 0.1 {
			factor = 0.1
		}
		interval = time.Duration(float64(interval) * factor)
	}
	return interval
}

// Wait blocks until a request to host is allowed by the current pacing and
// cooldown state.
func (l *Limiter) Wait(ctx context.Context, host string) error {
	if l == nil || strings.TrimSpace(host) == "" {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		state := l.hostLocked(host, l.now())
		now := l.now()
		target := state.next
		if state.cooldown.After(target) {
			target = state.cooldown
		}
		if target.After(now) {
			wait := target.Sub(now)
			l.mu.Unlock()
			if err := l.sleep(ctx, wait); err != nil {
				return err
			}
			continue
		}
		state.next = now.Add(l.intervalLocked(state))
		l.mu.Unlock()
		return nil
	}
}

// ObserveSuccess gradually removes the adaptive penalty after a healthy
// response.
func (l *Limiter) ObserveSuccess(host string) {
	if l == nil || strings.TrimSpace(host) == "" {
		return
	}
	l.mu.Lock()
	state, ok := l.hosts[host]
	if ok {
		state.failures = 0
		if state.extra > 0 {
			state.extra /= 2
			if state.extra < 10*time.Millisecond {
				state.extra = 0
			}
		}
		state.lastSeen = l.now()
	}
	l.mu.Unlock()
}

// ObserveFailure records a failed request and adapts the host pacing. The
// kind decides how aggressively to slow down.
func (l *Limiter) ObserveFailure(host string, kind retrypolicy.Kind, retryAfter time.Duration) {
	if l == nil || strings.TrimSpace(host) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	state := l.hostLocked(host, now)
	state.failures++
	policy := l.policy
	pushCooldown := func(d time.Duration) {
		if d <= 0 {
			return
		}
		if d > policy.MaxCooldown {
			d = policy.MaxCooldown
		}
		until := now.Add(d)
		if until.After(state.cooldown) {
			state.cooldown = until
		}
	}
	if retryAfter > 0 {
		pushCooldown(retryAfter)
	}
	seed := policy.MinInterval
	if seed <= 0 {
		seed = 500 * time.Millisecond
	}
	switch kind {
	case retrypolicy.KindRateLimited, retrypolicy.KindBlocked:
		if state.extra <= 0 {
			state.extra = seed
		} else {
			state.extra *= 2
		}
		if state.extra > policy.MaxExtra {
			state.extra = policy.MaxExtra
		}
		pushCooldown(state.extra)
	case retrypolicy.KindServer, retrypolicy.KindTimeout, retrypolicy.KindNetwork:
		if state.extra <= 0 {
			state.extra = seed
		} else {
			state.extra += seed
		}
		if state.extra > policy.MaxExtra {
			state.extra = policy.MaxExtra
		}
		pushCooldown(state.extra)
	}
}

// ReportBlocked applies a blocked cooldown for the URL's host and rotates the
// client's User-Agent when one is not explicitly fixed.
func (c *Client) ReportBlocked(rawURL string) {
	if c == nil {
		return
	}
	host := hostFromURL(rawURL)
	if c.limiter != nil && host != "" {
		c.limiter.ObserveFailure(host, retrypolicy.KindBlocked, 0)
	}
	c.RotateUserAgent()
}
