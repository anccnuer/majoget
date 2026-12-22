package netx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/text/encoding/unicode"

	"golang.org/x/net/html/charset"

	"legado-tui/internal/retrypolicy"
)

type Config struct {
	Timeout           time.Duration
	Proxy             string
	MaxBytes          int64
	SourceConcurrency int
	UserAgent         string
	RetryBaseDelay    time.Duration
	RetryMaxDelay     time.Duration
	RetryJitter       float64
	DefaultRetries    int
	RotateUA          bool
	Limiter           *Limiter
}

type Request struct {
	URL             string
	Method          string
	Body            string
	Headers         map[string]string
	Charset         string
	Retry           int
	RetryExplicit   bool
	MaxBytes        int64
	Timeout         time.Duration
	FollowRedirects *bool
}

type Response struct {
	URL    string
	Status int
	Header http.Header
	Body   string
	Bytes  []byte
}

type Client struct {
	sourceURL      string
	sourceHeaders  http.Header
	jar            *Jar
	httpClient     *http.Client
	transport      *http.Transport
	sem            chan struct{}
	maxBytes       int64
	uaMu           sync.Mutex
	userAgent      string
	uaIndex        int
	rotateUA       bool
	retryBase      time.Duration
	retryMax       time.Duration
	retryJitter    float64
	defaultRetries int
	timeout        time.Duration
	limiter        *Limiter
}

func NewClient(sourceURL string, headers map[string]string, jar *Jar, cfg Config) (*Client, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 16 << 20
	}
	if cfg.SourceConcurrency <= 0 {
		cfg.SourceConcurrency = 2
	}
	if cfg.DefaultRetries < 0 {
		cfg.DefaultRetries = 0
	} else if cfg.DefaultRetries == 0 {
		cfg.DefaultRetries = 2
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = 400 * time.Millisecond
	}
	if cfg.RetryMaxDelay <= 0 {
		cfg.RetryMaxDelay = 30 * time.Second
	}
	if cfg.RetryJitter == 0 {
		cfg.RetryJitter = 0.25
	}
	if cfg.RetryJitter < 0 {
		cfg.RetryJitter = 0
	}
	if cfg.RetryJitter > 1 {
		cfg.RetryJitter = 1
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	if strings.TrimSpace(cfg.Proxy) != "" {
		proxyURL, err := url.Parse(strings.TrimSpace(cfg.Proxy))
		if err != nil || proxyURL.Scheme == "" {
			return nil, fmt.Errorf("代理地址 %q 无效", cfg.Proxy)
		}
		switch strings.ToLower(proxyURL.Scheme) {
		case "http", "https":
			transport.Proxy = http.ProxyURL(proxyURL)
		case "socks5", "socks5h":
			dialer, err := proxy.FromURL(proxyURL, proxy.Direct)
			if err != nil {
				return nil, fmt.Errorf("SOCKS 代理 %q 无效: %w", cfg.Proxy, err)
			}
			if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
				transport.DialContext = contextDialer.DialContext
			} else {
				transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					return dialer.Dial(network, addr)
				}
			}
			transport.Proxy = nil
		default:
			return nil, fmt.Errorf("不支持的代理协议 %q（支持 http、https、socks5）", proxyURL.Scheme)
		}
	}
	if jar == nil {
		jar = NewJar()
	}
	client := &Client{
		sourceURL: sourceURL, sourceHeaders: toHeader(headers), jar: jar,
		httpClient: &http.Client{Transport: transport, Jar: jar, Timeout: cfg.Timeout},
		transport:  transport, sem: make(chan struct{}, cfg.SourceConcurrency),
		maxBytes: cfg.MaxBytes, retryBase: cfg.RetryBaseDelay, retryMax: cfg.RetryMaxDelay,
		retryJitter: cfg.RetryJitter, defaultRetries: cfg.DefaultRetries, timeout: cfg.Timeout,
		limiter: cfg.Limiter,
	}
	client.initUserAgent(cfg)
	return client, nil
}

func (c *Client) Jar() *Jar { return c.jar }

func (c *Client) Close() {
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *Client) acquire(ctx context.Context) error {
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) release() { <-c.sem }

func (c *Client) Fetch(ctx context.Context, req Request) (*Response, error) {
	return c.fetch(ctx, req, true)
}

func (c *Client) FetchBinary(ctx context.Context, req Request) (*Response, error) {
	return c.fetch(ctx, req, false)
}

func (c *Client) backoff() retrypolicy.Backoff {
	return retrypolicy.Backoff{Base: c.retryBase, Max: c.retryMax, Jitter: c.retryJitter}
}

func (c *Client) fetch(ctx context.Context, req Request, decode bool) (*Response, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	req.Method = strings.ToUpper(req.Method)
	retries := req.Retry
	if !req.RetryExplicit {
		retries = c.defaultRetries
	}
	if retries < 0 {
		retries = 0
	}
	attempts := retries + 1
	if attempts < 1 {
		attempts = 1
	}
	host := hostFromURL(req.URL)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c.limiter != nil && host != "" {
			if err := c.limiter.Wait(ctx, host); err != nil {
				return nil, err
			}
		}
		if err := c.acquire(ctx); err != nil {
			return nil, err
		}
		response, retryAfter, err := c.doOnce(ctx, req, decode)
		c.release()
		if err == nil {
			if c.limiter != nil && host != "" {
				c.limiter.ObserveSuccess(host)
			}
			return response, nil
		}
		kind := retrypolicy.Classify(err)
		if c.limiter != nil && host != "" {
			c.limiter.ObserveFailure(host, kind, retryAfter)
		}
		if kind == retrypolicy.KindBlocked {
			c.RotateUserAgent()
		}
		lastErr = err
		if ctx.Err() != nil || attempt == attempts-1 || !c.shouldRetry(ctx, req.Method, err) {
			break
		}
		delay := c.backoff().Delay(attempt, retryAfter)
		if err := retrypolicy.Sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) shouldRetry(ctx context.Context, method string, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	kind := retrypolicy.Classify(err)
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		if method != http.MethodGet && method != http.MethodHead {
			return httpErr.Status == http.StatusTooManyRequests || httpErr.Status == http.StatusServiceUnavailable
		}
		switch kind {
		case retrypolicy.KindRateLimited, retrypolicy.KindServer:
			return true
		}
		return false
	}
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	switch kind {
	case retrypolicy.KindTimeout, retrypolicy.KindNetwork:
		return true
	}
	return false
}

func (c *Client) doOnce(ctx context.Context, req Request, decode bool) (*Response, time.Duration, error) {
	request, err := http.NewRequestWithContext(ctx, req.Method, req.URL, strings.NewReader(req.Body))
	if err != nil {
		return nil, 0, retrypolicy.WithKind(retrypolicy.KindPermanent, fmt.Errorf("构造请求失败: %w", err))
	}
	headers := make(http.Header)
	for key, value := range c.sourceHeaders {
		headers[key] = append([]string(nil), value...)
	}
	for key, value := range req.Headers {
		headers.Set(key, value)
	}
	if headers.Get("User-Agent") == "" {
		headers.Set("User-Agent", c.UserAgent())
	}
	if req.Body != "" && headers.Get("Content-Type") == "" {
		trimmed := strings.TrimSpace(req.Body)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			headers.Set("Content-Type", "application/json; charset=UTF-8")
		} else {
			headers.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	request.Header = headers

	httpClient := *c.httpClient
	if req.Timeout > 0 {
		httpClient.Timeout = req.Timeout
	}
	if req.FollowRedirects != nil {
		if !*req.FollowRedirects {
			httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			}
		} else {
			httpClient.CheckRedirect = nil
		}
	}
	httpResponse, err := httpClient.Do(request)
	if err != nil {
		return nil, 0, fmt.Errorf("请求 %s 失败: %w", req.URL, err)
	}
	defer httpResponse.Body.Close()

	limit := c.maxBytes
	if req.MaxBytes > 0 && req.MaxBytes < limit {
		limit = req.MaxBytes
	}
	raw, readErr := io.ReadAll(io.LimitReader(httpResponse.Body, limit+1))
	if readErr != nil {
		return nil, 0, fmt.Errorf("读取响应失败: %w", readErr)
	}
	if int64(len(raw)) > limit {
		return nil, 0, retrypolicy.WithKind(retrypolicy.KindLocal, fmt.Errorf("响应超过 %d MiB 限制: %s", limit>>20, req.URL))
	}

	finalURL := req.URL
	if httpResponse.Request != nil && httpResponse.Request.URL != nil {
		finalURL = httpResponse.Request.URL.String()
	}
	allowRedirectResponse := req.FollowRedirects != nil && !*req.FollowRedirects &&
		httpResponse.StatusCode >= 300 && httpResponse.StatusCode < 400
	if (httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300) && !allowRedirectResponse {
		retryAfter := parseRetryAfter(httpResponse.Header.Get("Retry-After"))
		body := string(raw)
		if len(body) > 4096 {
			body = body[:4096]
		}
		return nil, retryAfter, &HTTPError{Status: httpResponse.StatusCode, URL: finalURL, Body: body, RetryAfter: retryAfter}
	}
	response := &Response{
		URL: finalURL, Status: httpResponse.StatusCode, Header: httpResponse.Header.Clone(), Bytes: raw,
	}
	if decode {
		text, err := decodeText(raw, httpResponse.Header.Get("Content-Type"), req.Charset)
		if err != nil {
			return nil, 0, retrypolicy.WithKind(retrypolicy.KindLocal, fmt.Errorf("响应解码失败: %w", err))
		}
		response.Body = text
	} else {
		response.Body = string(raw)
	}
	return response, 0, nil
}

func toHeader(values map[string]string) http.Header {
	header := make(http.Header, len(values))
	for key, value := range values {
		if strings.EqualFold(strings.TrimSpace(key), "proxy") {
			continue
		}
		header.Set(key, value)
	}
	return header
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return delay
		}
	}
	return 0
}

var (
	charsetParamPattern = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-zA-Z0-9._\-]+)`)
	metaCharsetPattern  = regexp.MustCompile(`(?i)<meta[^>]+charset\s*=\s*["']?\s*([a-zA-Z0-9._\-]+)`)
)

// decodeText prefers explicit declarations (rule charset, BOM, HTTP header,
// HTML meta), and otherwise assumes UTF-8. Assuming UTF-8 is important for JSON
// APIs that omit a charset parameter.
func decodeText(raw []byte, contentType, explicitCharset string) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	explicit := strings.ToLower(strings.TrimSpace(explicitCharset))
	if explicit != "" && explicit != "auto" && explicit != "escape" {
		return decodeWithLabel(raw, explicit)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		return string(raw[3:]), nil
	}
	if len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF)) {
		decoder := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
		decoded, err := decoder.Bytes(raw)
		return string(decoded), err
	}
	if label := charsetFromContentType(contentType); label != "" {
		return decodeWithLabel(raw, label)
	}
	sniffLen := len(raw)
	if sniffLen > 4096 {
		sniffLen = 4096
	}
	head := raw[:sniffLen]
	lowerHead := bytes.ToLower(head)
	if bytes.Contains(lowerHead, []byte("<meta")) {
		if match := metaCharsetPattern.FindSubmatch(head); match != nil {
			return decodeWithLabel(raw, string(match[1]))
		}
	}
	return string(bytes.ToValidUTF8(raw, []byte("\uFFFD"))), nil
}

func charsetFromContentType(contentType string) string {
	if contentType == "" {
		return ""
	}
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		if label := params["charset"]; label != "" {
			return strings.ToLower(strings.TrimSpace(label))
		}
	}
	if match := charsetParamPattern.FindStringSubmatch(contentType); match != nil {
		return strings.ToLower(match[1])
	}
	return ""
}

func decodeWithLabel(raw []byte, label string) (string, error) {
	label = strings.ToLower(strings.TrimSpace(label))
	if label == "" || label == "utf-8" || label == "utf8" {
		return string(bytes.ToValidUTF8(raw, []byte("\uFFFD"))), nil
	}
	enc, canonical := charset.Lookup(label)
	if enc == nil || canonical == "" {
		return "", fmt.Errorf("不支持的字符集 %q", label)
	}
	decoded, err := enc.NewDecoder().Bytes(raw)
	if err != nil {
		return "", fmt.Errorf("按 %s 解码失败: %w", label, err)
	}
	return string(decoded), nil
}
