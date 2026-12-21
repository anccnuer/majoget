package netx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestFetchDecodesCharsetsCookiesRedirectsAndPOST(t *testing.T) {
	var attempts atomic.Int32
	gbkBody, err := simplifiedchinese.GBK.NewEncoder().String(`<html><body>中文测试</body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/gbk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		_, _ = w.Write([]byte(gbkBody))
	})
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"中文🌙"}`))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc", Path: "/"})
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("sid")
		if err != nil || cookie.Value != "abc" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("secret"))
	})
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("arrived"))
	})
	mux.HandleFunc("/flaky", func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("recovered"))
	})
	mux.HandleFunc("/post", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Test") != "1" || r.Header.Get("X-Source") != "yes" {
			http.Error(w, "bad request metadata", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte("posted"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	jar := NewJar()
	client, err := NewClient(server.URL, map[string]string{"X-Source": "yes"}, jar, Config{
		Timeout: 5 * time.Second, MaxBytes: 1 << 20, SourceConcurrency: 1, RetryBaseDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	response, err := client.Fetch(context.Background(), Request{URL: server.URL + "/gbk"})
	if err != nil || !strings.Contains(response.Body, "中文测试") {
		t.Fatalf("gbk = %+v, %v", response, err)
	}
	response, err = client.Fetch(context.Background(), Request{URL: server.URL + "/json"})
	if err != nil || response.Body != `{"name":"中文🌙"}` {
		t.Fatalf("json = %+v, %v", response, err)
	}
	if _, err := client.Fetch(context.Background(), Request{URL: server.URL + "/login"}); err != nil {
		t.Fatal(err)
	}
	response, err = client.Fetch(context.Background(), Request{URL: server.URL + "/private"})
	if err != nil || response.Body != "secret" {
		t.Fatalf("cookie request = %+v, %v", response, err)
	}
	response, err = client.Fetch(context.Background(), Request{URL: server.URL + "/old"})
	if err != nil || response.Body != "arrived" || response.URL != server.URL+"/final" {
		t.Fatalf("redirect = %+v, %v", response, err)
	}
	response, err = client.Fetch(context.Background(), Request{URL: server.URL + "/flaky", Retry: 1})
	if err != nil || response.Body != "recovered" || attempts.Load() != 2 {
		t.Fatalf("retry = %+v attempts=%d err=%v", response, attempts.Load(), err)
	}
	response, err = client.Fetch(context.Background(), Request{
		URL: server.URL + "/post", Method: "POST", Body: "a=1", Headers: map[string]string{"X-Test": "1"},
	})
	if err != nil || response.Body != "posted" {
		t.Fatalf("post = %+v, %v", response, err)
	}
}

func TestFetchLimitsAndHTTPErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		case "/missing":
			http.Error(w, "nope", http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, nil, NewJar(), Config{MaxBytes: 1024, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Fetch(context.Background(), Request{URL: server.URL + "/large"}); err == nil || !strings.Contains(err.Error(), "限制") {
		t.Fatalf("large response error = %v", err)
	}
	_, err = client.Fetch(context.Background(), Request{URL: server.URL + "/missing", Retry: 2})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusNotFound {
		t.Fatalf("404 error = %v", err)
	}
}

func TestJarPersistenceAndRawCookies(t *testing.T) {
	jar := NewJar()
	base, _ := url.Parse("https://example.com/a/b")
	jar.SetCookies(base, []*http.Cookie{
		{Name: "root", Value: "1", Path: "/"},
		{Name: "scoped", Value: "2", Path: "/a"},
		{Name: "secure", Value: "3", Path: "/", Secure: true},
	})
	if err := jar.SetRaw("https://example.com/", "manual=value; other=x"); err != nil {
		t.Fatal(err)
	}
	records := jar.Records()
	reloaded := NewJar()
	reloaded.Load(records)

	httpURL, _ := url.Parse("http://example.com/a/b")
	names := map[string]bool{}
	for _, cookie := range reloaded.Cookies(httpURL) {
		names[cookie.Name] = true
	}
	if !names["root"] || !names["scoped"] || !names["manual"] || names["secure"] {
		t.Fatalf("cookies for http = %+v", names)
	}
	httpsURL, _ := url.Parse("https://example.com/a/b")
	foundSecure := false
	for _, cookie := range reloaded.Cookies(httpsURL) {
		if cookie.Name == "secure" {
			foundSecure = true
		}
	}
	if !foundSecure {
		t.Fatal("secure cookie missing on https")
	}
}
