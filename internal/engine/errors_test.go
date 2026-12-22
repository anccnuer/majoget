package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"legado-tui/internal/netx"
	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

func TestChapterContentClassifiesChallengeAndEmptyContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/challenge":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>Checking your browser</body></html>`))
		case "/empty":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><div class="other">no content here</div></body></html>`))
		case "/blank":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><div id="content">   </div></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	src := &source.BookSource{
		BookSourceURL: server.URL, BookSourceName: "测试源",
		RuleContent: &source.ContentRule{Content: "id.content@html"},
	}
	limiter := netx.NewLimiter(netx.LimiterPolicy{MinInterval: time.Millisecond})
	client, err := netx.NewClient(server.URL, nil, netx.NewJar(), netx.Config{
		Timeout: 2 * time.Second, MaxBytes: 1 << 20, SourceConcurrency: 1,
		RetryBaseDelay: time.Millisecond, RetryMaxDelay: 10 * time.Millisecond, RetryJitter: -1,
		RotateUA: true, Limiter: limiter,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	session := NewSession(src, client, rule.New())

	beforeUA := client.UserAgent()
	_, err = session.ChapterContent(context.Background(), Book{Name: "书"}, Chapter{URL: server.URL + "/challenge"}, "")
	if err == nil {
		t.Fatal("expected challenge error")
	}
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Stage != StageContent {
		t.Fatalf("error should carry StageContent: %v", err)
	}
	if kind := retrypolicy.Classify(err); kind != retrypolicy.KindBlocked {
		t.Fatalf("challenge kind = %s (%v), want blocked", kind, err)
	}
	if client.UserAgent() == beforeUA {
		t.Fatal("challenge page should rotate User-Agent")
	}

	_, err = session.ChapterContent(context.Background(), Book{Name: "书"}, Chapter{URL: server.URL + "/empty"}, "")
	if kind := retrypolicy.Classify(err); kind != retrypolicy.KindContent {
		t.Fatalf("empty kind = %s (%v), want content", kind, err)
	}

	_, err = session.ChapterContent(context.Background(), Book{Name: "书"}, Chapter{URL: server.URL + "/blank"}, "")
	if kind := retrypolicy.Classify(err); kind != retrypolicy.KindContent {
		t.Fatalf("blank kind = %s (%v), want content", kind, err)
	}
	if !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("blank error should preserve ErrEmptyContent: %v", err)
	}
}

func TestChapterContentRuleErrorIsPermanent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="content">正文</div></body></html>`))
	}))
	defer server.Close()
	raw := map[string]any{
		"bookSourceUrl": server.URL, "bookSourceName": "坏规则",
		"ruleContent": map[string]any{"content": "badSyntax[@"},
	}
	encoded, _ := json.Marshal(raw)
	var src source.BookSource
	if err := json.Unmarshal(encoded, &src); err != nil {
		t.Fatal(err)
	}
	client, err := netx.NewClient(server.URL, nil, netx.NewJar(), netx.Config{
		Timeout: 2 * time.Second, MaxBytes: 1 << 20, SourceConcurrency: 1,
		RetryBaseDelay: time.Millisecond, RetryMaxDelay: 10 * time.Millisecond, RetryJitter: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	session := NewSession(&src, client, rule.New())
	_, err = session.ChapterContent(context.Background(), Book{Name: "书"}, Chapter{URL: server.URL + "/c"}, "")
	if err == nil {
		t.Fatal("expected rule error")
	}
	if kind := retrypolicy.Classify(err); kind != retrypolicy.KindPermanent {
		t.Fatalf("rule error kind = %s (%v), want permanent", kind, err)
	}
}
