// Package retrypolicy centralizes failure classification and backoff policy
// shared by the HTTP client, the rule engine and download jobs.
package retrypolicy

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"time"
)

// Kind classifies why a request or chapter failed. It drives retry,
// per-host cooldowns and source fallback decisions.
type Kind string

const (
	KindUnknown     Kind = "unknown"
	KindTimeout     Kind = "timeout"
	KindNetwork     Kind = "network"
	KindRateLimited Kind = "rate_limited"
	KindServer      Kind = "server"
	KindBlocked     Kind = "blocked"
	KindContent     Kind = "content"
	KindPermanent   Kind = "permanent"
	KindLocal       Kind = "local"
	KindCanceled    Kind = "canceled"
)

// Classified is implemented by errors that know their failure kind. The
// interface lives here so low-level packages do not need to import each other.
type Classified interface {
	FailureKind() Kind
}

// Label returns a short Chinese description suitable for task details.
func (k Kind) Label() string {
	switch k {
	case KindTimeout:
		return "超时"
	case KindNetwork:
		return "网络错误"
	case KindRateLimited:
		return "请求限流"
	case KindServer:
		return "服务端错误"
	case KindBlocked:
		return "反爬拦截"
	case KindContent:
		return "正文解析"
	case KindPermanent:
		return "永久错误"
	case KindLocal:
		return "本地错误"
	case KindCanceled:
		return "已取消"
	}
	return "未知错误"
}

// KindError attaches a Kind to an existing error while preserving Unwrap so
// errors.Is/As checks in callers keep working.
type KindError struct {
	Kind Kind
	Err  error
}

func (e *KindError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Kind.Label()
}

func (e *KindError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *KindError) FailureKind() Kind {
	if e == nil {
		return KindUnknown
	}
	return e.Kind
}

// WithKind wraps err with kind. If err is nil the resulting error still
// carries the kind and uses its label as text.
func WithKind(kind Kind, err error) error {
	return &KindError{Kind: kind, Err: err}
}

// Classify inspects an error chain and returns its failure kind. Explicit
// Classified errors win over generic context/network detection.
func Classify(err error) Kind {
	if err == nil {
		return KindUnknown
	}
	if errors.Is(err, context.Canceled) {
		return KindCanceled
	}
	var classified Classified
	if errors.As(err, &classified) {
		if kind := classified.FailureKind(); kind != "" {
			return kind
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KindTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return KindTimeout
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return KindNetwork
	}
	if errors.As(err, &netErr) {
		return KindNetwork
	}
	return KindUnknown
}

// Retryable reports whether the same request/chapter may succeed after a
// short delay (for example a timeout, transient network error or rate limit).
func Retryable(kind Kind) bool {
	switch kind {
	case KindTimeout, KindNetwork, KindRateLimited, KindServer, KindBlocked, KindContent:
		return true
	}
	return false
}

// SourceRecoverable reports whether trying the same book on another source
// could plausibly succeed. Local disk/cache failures and cancellation never
// justify switching sources.
func SourceRecoverable(kind Kind) bool {
	switch kind {
	case KindTimeout, KindNetwork, KindRateLimited, KindServer, KindBlocked, KindContent, KindPermanent:
		return true
	}
	return false
}

// Backoff computes exponentially growing delays with equal jitter.
type Backoff struct {
	Base   time.Duration
	Max    time.Duration
	Jitter float64 // fraction of the capped delay used as jitter; 0 disables
}

const (
	defaultBackoffBase = 400 * time.Millisecond
	defaultBackoffMax  = 30 * time.Second
)

// Delay returns the wait before retry number attempt (0-based). retryAfter,
// when positive, is honored but still capped by Max.
func (b Backoff) Delay(attempt int, retryAfter time.Duration) time.Duration {
	base := b.Base
	if base <= 0 {
		base = defaultBackoffBase
	}
	maxDelay := b.Max
	if maxDelay <= 0 {
		maxDelay = defaultBackoffMax
	}
	if maxDelay < base {
		maxDelay = base
	}
	delay := base
	for i := 0; i < attempt && delay < maxDelay; i++ {
		if delay > maxDelay/2 {
			delay = maxDelay
			break
		}
		delay *= 2
	}
	if delay > maxDelay {
		delay = maxDelay
	}
	jitter := b.Jitter
	if jitter < 0 {
		jitter = 0
	}
	if jitter > 1 {
		jitter = 1
	}
	if jitter > 0 && delay > 0 {
		// Equal jitter: delay in [(1-jitter)*delay, delay].
		low := time.Duration(float64(delay) * (1 - jitter))
		span := delay - low
		if span > 0 {
			delay = low + time.Duration(rand.Float64()*float64(span))
		}
	}
	if retryAfter > delay {
		delay = retryAfter
	}
	if delay > maxDelay {
		delay = maxDelay
	}
	if delay < 0 {
		return 0
	}
	return delay
}

// Sleep waits for delay or returns early when ctx is done.
func Sleep(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var challengeMarkers = []string{
	"just a moment",
	"cf-browser-verification",
	"challenge-platform",
	"cf-chl",
	"cdn-cgi/challenge",
	"captcha",
	"验证码",
	"人机验证",
	"安全验证",
	"请完成验证",
	"滑动验证",
	"访问过于频繁",
	"操作过于频繁",
	"请求过于频繁",
	"geetest",
	"nc_1_n1z",
}

const challengeSniffLimit = 64 << 10

// LooksLikeChallenge reports whether a response body looks like an anti-bot
// verification/challenge page. Callers only use this to classify failures or
// penalize a host; successful content extraction is never rejected because of
// it.
func LooksLikeChallenge(body string) bool {
	if body == "" {
		return false
	}
	if len(body) > challengeSniffLimit {
		body = body[:challengeSniffLimit]
	}
	lower := strings.ToLower(body)
	for _, marker := range challengeMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
