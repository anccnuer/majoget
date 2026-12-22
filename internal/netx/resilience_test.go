package netx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"legado-tui/internal/retrypolicy"
)

func TestFetchRetriesRequestTimeout(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			time.Sleep(150 * time.Millisecond)
		}
		_, _ = w.Write([]byte("recovered"))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{
		Timeout: 60 * time.Millisecond, RetryBaseDelay: time.Millisecond,
		RetryMaxDelay: 5 * time.Millisecond, RetryJitter: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	response, err := client.Fetch(context.Background(), Request{URL: server.URL})
	if err != nil {
		t.Fatalf("expected timeout retry to succeed, got %v", err)
	}
	if response.Body != "recovered" || attempts.Load() != 2 {
		t.Fatalf("body=%q attempts=%d", response.Body, attempts.Load())
	}
}

func TestFetchDoesNotRetryCanceledParentContext(t *testing.T) {
	var attempts atomic.Int32
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte("late"))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{
		Timeout: 5 * time.Second, RetryBaseDelay: time.Millisecond, RetryMaxDelay: 5 * time.Millisecond, RetryJitter: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	start := time.Now()
	_, err = client.Fetch(ctx, Request{URL: server.URL})
	if err == nil {
		t.Fatal("expected error for canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled chain", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
	if time.Since(start) > time.Second {
		t.Fatal("canceled request returned too slowly")
	}
}

func TestDefaultRetriesAndExplicitRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "busy", http.StatusInternalServerError)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{
		Timeout: time.Second, RetryBaseDelay: time.Millisecond, RetryMaxDelay: 5 * time.Millisecond, RetryJitter: -1,
		DefaultRetries: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	_, err = client.Fetch(context.Background(), Request{URL: server.URL})
	if got := attempts.Load(); got != 3 {
		t.Fatalf("default retries attempts = %d, want 3 (err=%v)", got, err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || retrypolicy.Classify(err) != retrypolicy.KindServer {
		t.Fatalf("expected server HTTPError, got %v kind=%s", err, retrypolicy.Classify(err))
	}

	attempts.Store(0)
	_, err = client.Fetch(context.Background(), Request{URL: server.URL, Retry: 0, RetryExplicit: true})
	if got := attempts.Load(); got != 1 {
		t.Fatalf("explicit retry 0 attempts = %d, want 1 (err=%v)", got, err)
	}
	if retrypolicy.Classify(err) != retrypolicy.KindServer {
		t.Fatalf("kind = %s, want server", retrypolicy.Classify(err))
	}
}

func TestPermanentStatusNotRetried(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{
		Timeout: time.Second, RetryBaseDelay: time.Millisecond, RetryMaxDelay: 5 * time.Millisecond, RetryJitter: -1,
		DefaultRetries: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Fetch(context.Background(), Request{URL: server.URL})
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
	if retrypolicy.Classify(err) != retrypolicy.KindPermanent {
		t.Fatalf("kind = %s, want permanent", retrypolicy.Classify(err))
	}
}

func TestSemaphoreReleasedDuringBackoff(t *testing.T) {
	firstAttempt := make(chan struct{}, 1)
	var slowAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			if slowAttempts.Add(1) == 1 {
				firstAttempt <- struct{}{}
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("slow-ok"))
		case "/fast":
			_, _ = w.Write([]byte("fast-ok"))
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{
		Timeout: time.Second, SourceConcurrency: 1,
		RetryBaseDelay: 120 * time.Millisecond, RetryMaxDelay: 500 * time.Millisecond, RetryJitter: -1,
		DefaultRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	doneSlow := make(chan error, 1)
	go func() {
		_, err := client.Fetch(context.Background(), Request{URL: server.URL + "/slow"})
		doneSlow <- err
	}()
	<-firstAttempt
	time.Sleep(10 * time.Millisecond)
	start := time.Now()
	if _, err := client.Fetch(context.Background(), Request{URL: server.URL + "/fast"}); err != nil {
		t.Fatalf("fast request failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 60*time.Millisecond {
		t.Fatalf("fast request blocked by backoff semaphore for %v", elapsed)
	}
	select {
	case err := <-doneSlow:
		if err != nil {
			t.Fatalf("slow request failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow request timed out")
	}
}

func TestUserAgentRotationAndExplicitHeader(t *testing.T) {
	var gotUA atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA.Store(r.Header.Get("User-Agent"))
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, nil, NewJar(), Config{Timeout: time.Second, RotateUA: true})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	first := client.UserAgent()
	if first == "" || first == defaultUserAgent {
		t.Fatalf("expected pool UA, got %q", first)
	}
	if _, err := client.Fetch(context.Background(), Request{URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if gotUA.Load().(string) != first {
		t.Fatalf("request UA = %q, want %q", gotUA.Load(), first)
	}
	client.RotateUserAgent()
	second := client.UserAgent()
	if second == first {
		t.Fatalf("UA did not rotate: %q", second)
	}
	if _, err := client.Fetch(context.Background(), Request{URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if gotUA.Load().(string) != second {
		t.Fatalf("rotated request UA = %q, want %q", gotUA.Load(), second)
	}

	explicit, err := NewClient(server.URL, map[string]string{"User-Agent": "CustomUA/1.0"}, NewJar(), Config{Timeout: time.Second, RotateUA: true})
	if err != nil {
		t.Fatal(err)
	}
	defer explicit.Close()
	if explicit.UserAgent() != "CustomUA/1.0" {
		t.Fatalf("explicit UA = %q", explicit.UserAgent())
	}
	explicit.RotateUserAgent()
	if explicit.UserAgent() != "CustomUA/1.0" {
		t.Fatalf("explicit UA rotated unexpectedly: %q", explicit.UserAgent())
	}
	if _, err := explicit.Fetch(context.Background(), Request{URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if gotUA.Load().(string) != "CustomUA/1.0" {
		t.Fatalf("request explicit UA = %q", gotUA.Load())
	}

	rotateBlocked, err := NewClient(server.URL, nil, NewJar(), Config{Timeout: time.Second, RotateUA: true, Limiter: NewLimiter(LimiterPolicy{MinInterval: time.Millisecond, Jitter: 0})})
	if err != nil {
		t.Fatal(err)
	}
	defer rotateBlocked.Close()
	before := rotateBlocked.UserAgent()
	rotateBlocked.ReportBlocked(server.URL)
	if rotateBlocked.UserAgent() == before {
		t.Fatal("ReportBlocked did not rotate UA")
	}
}

func TestLimiterSpacingCooldownAndRecovery(t *testing.T) {
	now := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	var sleeps []time.Duration
	limiter := NewLimiter(LimiterPolicy{MinInterval: 100 * time.Millisecond, Jitter: 0, MaxCooldown: time.Second, MaxExtra: 500 * time.Millisecond})
	limiter.now = func() time.Time { return now }
	limiter.sleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		sleeps = append(sleeps, d)
		now = now.Add(d)
		return nil
	}
	host := "example.test"
	if err := limiter.Wait(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	if len(sleeps) != 0 {
		t.Fatalf("first wait slept %v", sleeps)
	}
	if err := limiter.Wait(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	if len(sleeps) != 1 || sleeps[0] != 100*time.Millisecond {
		t.Fatalf("second wait sleeps = %v, want 100ms", sleeps)
	}
	// Other hosts are isolated.
	if err := limiter.Wait(context.Background(), "other.test"); err != nil {
		t.Fatal(err)
	}
	if len(sleeps) != 1 {
		t.Fatalf("other host should not wait: %v", sleeps)
	}

	// Rate limit with Retry-After caps cooldown and increases extra spacing.
	sleeps = nil
	limiter.ObserveFailure(host, retrypolicy.KindRateLimited, 5*time.Second)
	if err := limiter.Wait(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("cooldown wait = %v, want capped 1s", sleeps)
	}
	sleeps = nil
	limiter.ObserveSuccess(host)
	if err := limiter.Wait(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	// Spacing already reserved by the previous request still holds (200ms).
	if len(sleeps) != 1 || sleeps[0] != 200*time.Millisecond {
		t.Fatalf("post-success first wait = %v, want 200ms", sleeps)
	}
	sleeps = nil
	if err := limiter.Wait(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	// base 100ms + extra halved from 100ms to 50ms = 150ms.
	if len(sleeps) != 1 || sleeps[0] != 150*time.Millisecond {
		t.Fatalf("recovery wait = %v, want 150ms", sleeps)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Wait(canceled, host); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait error = %v", err)
	}
}

func TestLimiterChallengesAndHostHelper(t *testing.T) {
	if got := hostFromURL("https://Example.COM:443/path?q=1"); got != "example.com:443" {
		t.Fatalf("hostFromURL = %q", got)
	}
	if got := hostFromURL("not a url"); got != "" {
		t.Fatalf("invalid hostFromURL = %q", got)
	}
	body := "<html><title>Just a moment...</title></html>"
	httpErr := &HTTPError{Status: http.StatusOK, URL: "https://example.com", Body: body}
	if kind := retrypolicy.Classify(httpErr); kind != retrypolicy.KindBlocked {
		t.Fatalf("challenge HTTPError kind = %s", kind)
	}
	if !retrypolicy.LooksLikeChallenge(strings.ToLower(body)) {
		t.Fatal("challenge body not detected")
	}
	if kind := retrypolicy.Classify(&HTTPError{Status: http.StatusForbidden}); kind != retrypolicy.KindBlocked {
		t.Fatalf("403 kind = %s", kind)
	}
	if kind := retrypolicy.Classify(&HTTPError{Status: http.StatusTooManyRequests}); kind != retrypolicy.KindRateLimited {
		t.Fatalf("429 kind = %s", kind)
	}
}
