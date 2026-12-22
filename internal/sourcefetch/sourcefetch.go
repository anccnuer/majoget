// Package sourcefetch loads book source JSON from local files or http(s) URLs.
//
// It is shared by the TUI and the CLI so that "import from URL" behaves the
// same everywhere: the configured proxy and timeout apply, responses are
// decoded from the declared charset (GBK, UTF-16, ...), redirects are followed
// and the download size is bounded.
package sourcefetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"legado-tui/internal/netx"
)

// DefaultMaxBytes caps one imported document. Book source repositories often
// pack hundreds of sources into a single JSON array, so this is larger than the
// per-file limit used when scanning the source directory.
const DefaultMaxBytes int64 = 32 << 20

const defaultTimeout = 20 * time.Second

// Options configures network imports. All fields are optional.
type Options struct {
	Timeout   time.Duration
	Proxy     string
	MaxBytes  int64
	UserAgent string
}

// Result is one loaded document. Origin is the local path or the final URL
// after redirects.
type Result struct {
	Data        []byte
	Requested   string
	Origin      string
	FromNetwork bool
	Bytes       int
}

// Normalize trims whitespace and the quotes users often paste along with paths
// and URLs (for example when copying a Windows "Copy as path" value).
func Normalize(target string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(target), `"'`))
}

// IsNetwork reports whether target is an http(s) URL.
func IsNetwork(target string) bool {
	parsed, err := url.Parse(Normalize(target))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return scheme == "http" || scheme == "https"
}

// Load reads a book source document from a local path, a file:// URL or an
// http(s) URL. It does not parse the JSON; callers use source.ParseDocument.
func Load(ctx context.Context, target string, opts Options) (*Result, error) {
	target = Normalize(target)
	if target == "" {
		return nil, errors.New("没有提供书源地址")
	}
	if IsNetwork(target) {
		return loadHTTP(ctx, target, opts)
	}
	if parsed, err := url.Parse(target); err == nil && strings.Contains(target, "://") && !strings.EqualFold(parsed.Scheme, "file") {
		return nil, fmt.Errorf("不支持的书源地址 %q（支持本地路径、file://、http:// 或 https://）", target)
	}
	path, err := localPath(target)
	if err != nil {
		return nil, err
	}
	return loadFile(path, target, opts)
}

// SizeText renders a byte count for import summaries.
func SizeText(bytes int) string {
	switch {
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/(1<<10))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func maxBytes(opts Options) int64 {
	if opts.MaxBytes > 0 {
		return opts.MaxBytes
	}
	return DefaultMaxBytes
}

// localPath converts a file:// URL to a filesystem path. Other targets are
// returned unchanged.
func localPath(target string) (string, error) {
	parsed, err := url.Parse(target)
	if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
		return target, nil
	}
	if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
		return "", fmt.Errorf("不支持 file:// 远程主机 %q", parsed.Host)
	}
	path := parsed.Path
	if path == "" {
		path = parsed.Opaque
	}
	if path == "" {
		return "", errors.New("file:// 地址里没有路径")
	}
	// Windows file URLs look like /C:/dir/name.json; the leading slash is not
	// part of the path.
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path), nil
}

func loadFile(path, requested string, opts Options) (*Result, error) {
	limit := maxBytes(opts)
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读取书源文件失败: %w", err)
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil && info.IsDir() {
		return nil, fmt.Errorf("读取书源文件失败: %s 是目录", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取书源文件失败: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("书源文件超过 %d MiB 限制: %s", limit>>20, path)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("书源文件为空: %s", path)
	}
	return &Result{Data: data, Requested: requested, Origin: path, Bytes: len(data)}, nil
}

func loadHTTP(ctx context.Context, target string, opts Options) (*Result, error) {
	limit := maxBytes(opts)
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	client, err := netx.NewClient(target, nil, nil, netx.Config{
		Timeout:           timeout,
		Proxy:             opts.Proxy,
		MaxBytes:          limit,
		SourceConcurrency: 1,
		UserAgent:         opts.UserAgent,
	})
	if err != nil {
		return nil, fmt.Errorf("下载书源失败: %w", err)
	}
	defer client.Close()

	response, err := client.Fetch(ctx, netx.Request{
		URL: target, Method: http.MethodGet, Retry: 1, RetryExplicit: true, MaxBytes: limit,
	})
	if err != nil {
		return nil, describeHTTPError(err, timeout)
	}
	body := strings.TrimSpace(response.Body)
	if body == "" {
		return nil, fmt.Errorf("下载书源失败: %s 返回了空内容", response.URL)
	}
	if looksLikeHTML(body) {
		return nil, fmt.Errorf("下载书源失败: %s 返回的是网页而不是书源 JSON（地址可能失效、需要登录，或触发了防盗链）", response.URL)
	}
	return &Result{
		Data: []byte(response.Body), Requested: target, Origin: response.URL,
		FromNetwork: true, Bytes: len(response.Bytes),
	}, nil
}

func looksLikeHTML(body string) bool {
	lower := strings.ToLower(strings.TrimSpace(body))
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

// describeHTTPError turns low-level failures into messages that tell the user
// what to do next instead of dumping a Go error chain.
func describeHTTPError(err error, timeout time.Duration) error {
	var httpErr *netx.HTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Status {
		case http.StatusNotFound, http.StatusGone:
			return fmt.Errorf("下载书源失败: %s 不存在（HTTP %d），请检查链接", httpErr.URL, httpErr.Status)
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("下载书源失败: %s 拒绝访问（HTTP %d），可能需要登录或 Cookie", httpErr.URL, httpErr.Status)
		case http.StatusTooManyRequests:
			return fmt.Errorf("下载书源失败: %s 请求过于频繁（HTTP 429），稍后再试", httpErr.URL)
		}
		return fmt.Errorf("下载书源失败: HTTP %d: %s", httpErr.Status, httpErr.URL)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("下载书源超时（%s），请检查网络或代理设置", timeout)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("下载书源超时（%s），请检查网络或代理设置", timeout)
	}
	return fmt.Errorf("下载书源失败: %w", err)
}
