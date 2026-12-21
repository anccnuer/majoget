package sourcefetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const sampleDocument = `[
	{"bookSourceUrl":"https://one.test","bookSourceName":"一号源"},
	{"bookSourceUrl":"https://two.test","bookSourceName":"二号源"}
]`

func TestLoadLocalFileAndFileURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.json")
	if err := os.WriteFile(path, []byte(sampleDocument), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Load(context.Background(), `"`+path+`"`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.FromNetwork || result.Origin != path || result.Bytes != len(sampleDocument) {
		t.Fatalf("unexpected local result: %+v", result)
	}
	if !strings.Contains(string(result.Data), "一号源") {
		t.Fatalf("data = %q", result.Data)
	}

	fileURL := "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/")
	fromURL, err := Load(context.Background(), fileURL, Options{})
	if err != nil {
		t.Fatalf("file URL %s: %v", fileURL, err)
	}
	if fromURL.FromNetwork || !strings.Contains(string(fromURL.Data), "二号源") {
		t.Fatalf("unexpected file URL result: %+v", fromURL)
	}
}

func TestLoadLocalFileErrors(t *testing.T) {
	if _, err := Load(context.Background(), filepath.Join(t.TempDir(), "missing.json"), Options{}); err == nil || !strings.Contains(err.Error(), "读取书源文件失败") {
		t.Fatalf("missing file error = %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(context.Background(), empty, Options{}); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Fatalf("empty file error = %v", err)
	}
	if _, err := Load(context.Background(), t.TempDir(), Options{}); err == nil || !strings.Contains(err.Error(), "是目录") {
		t.Fatalf("directory error = %v", err)
	}
	if _, err := Load(context.Background(), "ftp://example.test/a.json", Options{}); err == nil || !strings.Contains(err.Error(), "不支持的书源地址") {
		t.Fatalf("unsupported scheme error = %v", err)
	}
}

func TestLoadHTTPFollowsRedirectsDecodesCharsetAndSendsUA(t *testing.T) {
	var sawUA string
	mux := http.NewServeMux()
	mux.HandleFunc("/sources.json", func(w http.ResponseWriter, r *http.Request) {
		sawUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleDocument))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/sources.json", http.StatusFound)
	})
	mux.HandleFunc("/gbk.json", func(w http.ResponseWriter, r *http.Request) {
		encoded, err := simplifiedchinese.GBK.NewEncoder().String(sampleDocument)
		if err != nil {
			t.Errorf("encode gbk: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=gbk")
		_, _ = w.Write([]byte(encoded))
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>登录后下载</body></html>"))
	})
	mux.HandleFunc("/missing.json", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/large.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("x", (1<<20)+1)))
	})
	mux.HandleFunc("/slow.json", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(sampleDocument))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	result, err := Load(context.Background(), server.URL+"/redirect", Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !result.FromNetwork || result.Origin != server.URL+"/sources.json" {
		t.Fatalf("redirect origin = %+v", result)
	}
	if !strings.Contains(string(result.Data), "一号源") {
		t.Fatalf("redirect data = %q", result.Data)
	}
	if sawUA == "" {
		t.Fatal("request did not send a User-Agent")
	}

	gbk, err := Load(context.Background(), server.URL+"/gbk.json", Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gbk.Data), "一号源") {
		t.Fatalf("gbk data was not decoded to UTF-8: %q", gbk.Data)
	}

	if _, err := Load(context.Background(), server.URL+"/page", Options{Timeout: 5 * time.Second}); err == nil || !strings.Contains(err.Error(), "网页而不是书源 JSON") {
		t.Fatalf("html page error = %v", err)
	}
	if _, err := Load(context.Background(), server.URL+"/missing.json", Options{Timeout: 5 * time.Second}); err == nil || !strings.Contains(err.Error(), "不存在（HTTP 404）") {
		t.Fatalf("404 error = %v", err)
	}
	if _, err := Load(context.Background(), server.URL+"/large.json", Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20}); err == nil || !strings.Contains(err.Error(), "MiB 限制") {
		t.Fatalf("size limit error = %v", err)
	}
	if _, err := Load(context.Background(), server.URL+"/slow.json", Options{Timeout: 50 * time.Millisecond}); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestLoadHTTPRejectsUnsupportedProxy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleDocument))
	}))
	defer server.Close()

	_, err := Load(context.Background(), server.URL, Options{Proxy: "ftp://127.0.0.1:9"})
	if err == nil || !strings.Contains(err.Error(), "不支持的代理协议") {
		t.Fatalf("proxy error = %v", err)
	}
}

func TestNormalizeAndIsNetwork(t *testing.T) {
	if got := Normalize(`  "  https://example.test/a.json  "  `); got != "https://example.test/a.json" {
		t.Fatalf("Normalize = %q", got)
	}
	if !IsNetwork("https://example.test/a.json") || !IsNetwork("HTTP://example.test") {
		t.Fatal("expected http(s) targets to be detected")
	}
	for _, target := range []string{`C:\source\a.json`, "/tmp/a.json", "file:///tmp/a.json", "ftp://example.test/a.json", ""} {
		if IsNetwork(target) {
			t.Fatalf("IsNetwork(%q) = true", target)
		}
	}
}
