package sourceclient

import (
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/netx"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

// Bundle owns a network client and an engine session for one source.
type Bundle struct {
	Session *engine.Session
	Client  *netx.Client
	store   *store.Store
}

// NewLimiter builds the process-wide per-host limiter from settings.
func NewLimiter(settings config.Settings) *netx.Limiter {
	return netx.NewLimiter(limiterPolicy(settings))
}

// ApplyLimiterPolicy updates a shared limiter after settings change.
func ApplyLimiterPolicy(limiter *netx.Limiter, settings config.Settings) {
	if limiter == nil {
		return
	}
	limiter.SetPolicy(limiterPolicy(settings))
}

func limiterPolicy(settings config.Settings) netx.LimiterPolicy {
	policy := netx.LimiterPolicy{
		MinInterval: time.Duration(settings.RequestIntervalMs) * time.Millisecond,
		Jitter:      0.25,
	}
	if settings.MaxBackoffSec > 0 {
		policy.MaxCooldown = time.Duration(settings.MaxBackoffSec) * time.Second
	}
	return policy
}

type OpenOptions struct {
	// DisableDefaultRetries lets a caller (for example the CLI download loop)
	// own chapter-level retries instead of multiplying request retries.
	DisableDefaultRetries bool
}

func Open(src *source.BookSource, st *store.Store, settings config.Settings, limiter *netx.Limiter) (*Bundle, error) {
	return OpenWithOptions(src, st, settings, limiter, OpenOptions{})
}

func OpenWithOptions(src *source.BookSource, st *store.Store, settings config.Settings, limiter *netx.Limiter, opts OpenOptions) (*Bundle, error) {
	state, err := st.GetSourceState(src.BookSourceURL)
	if err != nil {
		return nil, err
	}
	jar := netx.NewJar()
	jar.Load(state.Cookies)
	maxDelay := time.Duration(settings.MaxBackoffSec) * time.Second
	retries := 0
	if !opts.DisableDefaultRetries {
		retries = 2
	} else {
		retries = -1
	}
	client, err := netx.NewClient(src.BookSourceURL, src.HeaderMap(), jar, netx.Config{
		Timeout:           time.Duration(settings.HTTPTimeoutSec) * time.Second,
		Proxy:             settings.Proxy,
		MaxBytes:          16 << 20,
		SourceConcurrency: settings.SourceConcurrency,
		RetryMaxDelay:     maxDelay,
		DefaultRetries:    retries,
		RotateUA:          settings.RotateUA,
		Limiter:           limiter,
	})
	if err != nil {
		return nil, err
	}
	session := engine.NewSession(src, client, rule.New())
	session.SetVariable(state.Variable)
	session.SetSourceKV(state.SourceKV)
	return &Bundle{Session: session, Client: client, store: st}, nil
}

// Persist saves cookies and source variables changed during the last calls.
func (b *Bundle) Persist() {
	if b == nil || b.store == nil || b.Session == nil {
		return
	}
	_ = b.store.SaveCookies(b.Session.Source.BookSourceURL, b.Client.Jar().Records())
	_ = b.store.SaveVariable(b.Session.Source.BookSourceURL, b.Session.Variable())
	_ = b.store.SaveSourceKV(b.Session.Source.BookSourceURL, b.Session.SourceKV())
}

func (b *Bundle) Close() {
	if b != nil && b.Client != nil {
		b.Client.Close()
	}
}
