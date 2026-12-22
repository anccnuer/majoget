package retrypolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

type fakeTimeoutError struct{}

func (fakeTimeoutError) Error() string   { return "i/o timeout" }
func (fakeTimeoutError) Timeout() bool   { return true }
func (fakeTimeoutError) Temporary() bool { return true }

type fakeNetError struct{}

func (fakeNetError) Error() string   { return "connection reset" }
func (fakeNetError) Timeout() bool   { return false }
func (fakeNetError) Temporary() bool { return true }

func TestClassifyKinds(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Kind
	}{
		{"nil", nil, KindUnknown},
		{"canceled", fmt.Errorf("request failed: %w", context.Canceled), KindCanceled},
		{"deadline", fmt.Errorf("request failed: %w", context.DeadlineExceeded), KindTimeout},
		{"net timeout", fakeTimeoutError{}, KindTimeout},
		{"net timeout wrapped", fmt.Errorf("dial: %w", fakeTimeoutError{}), KindTimeout},
		{"net down", fakeNetError{}, KindNetwork},
		{"eof", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), KindNetwork},
		{"explicit", WithKind(KindBlocked, errors.New("challenge page")), KindBlocked},
		{"explicit wrapped", fmt.Errorf("stage: %w", WithKind(KindRateLimited, errors.New("429"))), KindRateLimited},
		{"plain", errors.New("some parse error"), KindUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got != tc.want {
				t.Fatalf("Classify(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestRetryAndSourceRecoverable(t *testing.T) {
	retryable := []Kind{KindTimeout, KindNetwork, KindRateLimited, KindServer, KindBlocked, KindContent}
	for _, kind := range retryable {
		if !Retryable(kind) {
			t.Errorf("Retryable(%q) = false, want true", kind)
		}
		if !SourceRecoverable(kind) {
			t.Errorf("SourceRecoverable(%q) = false, want true", kind)
		}
	}
	for _, kind := range []Kind{KindPermanent, KindLocal, KindCanceled, KindUnknown} {
		if Retryable(kind) {
			t.Errorf("Retryable(%q) = true, want false", kind)
		}
	}
	if !SourceRecoverable(KindPermanent) {
		t.Error("SourceRecoverable(permanent) = false, want true")
	}
	for _, kind := range []Kind{KindLocal, KindCanceled, KindUnknown} {
		if SourceRecoverable(kind) {
			t.Errorf("SourceRecoverable(%q) = true, want false", kind)
		}
	}
}

func TestBackoffDelay(t *testing.T) {
	b := Backoff{Base: 100 * time.Millisecond, Max: 500 * time.Millisecond, Jitter: 0}
	wants := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		500 * time.Millisecond,
		500 * time.Millisecond,
	}
	for attempt, want := range wants {
		if got := b.Delay(attempt, 0); got != want {
			t.Fatalf("Delay(%d) = %v, want %v", attempt, got, want)
		}
	}
	if got := b.Delay(0, 2*time.Second); got != 500*time.Millisecond {
		t.Fatalf("Retry-After not capped: got %v", got)
	}
	if got := b.Delay(0, 300*time.Millisecond); got != 300*time.Millisecond {
		t.Fatalf("Retry-After not honored: got %v", got)
	}
	// Defaults.
	defaults := Backoff{}
	if got := defaults.Delay(0, 0); got != defaultBackoffBase {
		t.Fatalf("default Delay(0) = %v", got)
	}
	if got := defaults.Delay(20, 0); got != defaultBackoffMax {
		t.Fatalf("default max cap = %v, want %v", got, defaultBackoffMax)
	}
}

func TestBackoffJitterBounds(t *testing.T) {
	b := Backoff{Base: 200 * time.Millisecond, Max: 5 * time.Second, Jitter: 0.25}
	for i := 0; i < 200; i++ {
		attempt := i % 5
		plain := Backoff{Base: b.Base, Max: b.Max}.Delay(attempt, 0)
		got := b.Delay(attempt, 0)
		low := time.Duration(float64(plain) * 0.75)
		if got < low || got > plain {
			t.Fatalf("jittered delay %v out of [%v, %v]", got, low, plain)
		}
	}
}

func TestSleepCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := Sleep(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep error = %v, want context.Canceled", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("Sleep did not return promptly on cancel")
	}
}

func TestLooksLikeChallenge(t *testing.T) {
	challengePages := []string{
		"<html><title>Just a moment...</title></html>",
		"<div class=\"cf-browser-verification\"></div>",
		"<script src=\"/cdn-cgi/challenge-platform/...\"></script>",
		"<p>请输入验证码后继续访问</p>",
		"<p>您的访问过于频繁，请稍后再试</p>",
		"<div id=\"captcha\"></div>",
	}
	for _, body := range challengePages {
		if !LooksLikeChallenge(body) {
			t.Errorf("LooksLikeChallenge(%q) = false, want true", body)
		}
	}
	normal := []string{"", "第一章 开始\n这是正常正文，讲了一个故事。", "<html><body><div id=content>正文内容</div></body></html>"}
	for _, body := range normal {
		if LooksLikeChallenge(body) {
			t.Errorf("LooksLikeChallenge(%q) = true, want false", body)
		}
	}
}

func TestKindError(t *testing.T) {
	base := errors.New("boom")
	wrapped := WithKind(KindBlocked, base)
	if wrapped.Error() != "boom" {
		t.Fatalf("Error() = %q", wrapped.Error())
	}
	if !errors.Is(wrapped, base) {
		t.Fatal("KindError should unwrap to base")
	}
	if got := Classify(wrapped); got != KindBlocked {
		t.Fatalf("Classify = %q, want blocked", got)
	}
	empty := WithKind(KindLocal, nil)
	if empty.Error() != "本地错误" {
		t.Fatalf("empty KindError text = %q", empty.Error())
	}
	var netErr net.Error
	if errors.As(errors.New("x"), &netErr) {
		t.Fatal("unexpected net.Error")
	}
}
