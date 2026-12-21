package engine

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"

	"legado-tui/internal/jsenv"
	"legado-tui/internal/netx"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

// Session is a per-book-source runtime: one cookie jar, one HTTP client, one
// persisted variable and a frozen source definition.
type Session struct {
	Source *source.BookSource
	Client *netx.Client
	Rules  *rule.Engine

	mu       sync.Mutex
	variable string
}

func NewSession(src *source.BookSource, client *netx.Client, rules *rule.Engine) *Session {
	if rules == nil {
		rules = rule.New()
	}
	return &Session{Source: src, Client: client, Rules: rules}
}

func (s *Session) SetVariable(value string) {
	s.mu.Lock()
	s.variable = value
	s.mu.Unlock()
}

func (s *Session) Variable() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.variable
}

func (s *Session) sourceMap() map[string]any {
	src := s.Source
	return map[string]any{
		"bookSourceUrl":   src.BookSourceURL,
		"bookSourceName":  src.BookSourceName,
		"bookSourceGroup": src.BookSourceGroup,
		"bookSourceType":  src.BookSourceType,
		"customOrder":     src.CustomOrder,
	}
}

func bookObjectMap(book Book) map[string]any {
	return map[string]any{
		"name":               book.Name,
		"author":             book.Author,
		"intro":              book.Intro,
		"kind":               book.Kind,
		"bookUrl":            book.BookURL,
		"tocUrl":             book.TOCURL,
		"coverUrl":           book.CoverURL,
		"latestChapterTitle": book.LastChapter,
		"wordCount":          book.WordCount,
		"origin":             book.SourceURL,
		"originName":         book.SourceName,
	}
}

func chapterObjectMap(chapter Chapter) map[string]any {
	return map[string]any{
		"index":    chapter.Index,
		"title":    chapter.Title,
		"url":      chapter.URL,
		"isVolume": chapter.IsVolume,
		"isVip":    chapter.IsVIP,
	}
}

func (s *Session) newRuleContext(requestCtx context.Context, baseURL, key string, page int) *rule.Context {
	rc := &rule.Context{
		BaseURL:  baseURL,
		Redirect: baseURL,
		Key:      key,
		Page:     page,
		JSLib:    s.Source.JSLib,
		Source:   s.sourceMap(),
		GetVar:   s.Variable,
		SetVar:   s.SetVariable,
	}
	rc.HTTP = func(req jsenv.HTTPRequest) (jsenv.HTTPResponse, error) {
		return s.scriptHTTP(requestCtx, rc, req)
	}
	return rc
}

func (s *Session) scriptHTTP(requestCtx context.Context, parent *rule.Context, req jsenv.HTTPRequest) (jsenv.HTTPResponse, error) {
	baseURL := s.Source.BookSourceURL
	if parent != nil && parent.BaseURL != "" {
		baseURL = parent.BaseURL
	}
	rc := s.newRuleContext(requestCtx, baseURL, "", 0)
	if parent != nil {
		rc.Book = parent.Book
		rc.Chapter = parent.Chapter
		rc.Key = parent.Key
		rc.Page = parent.Page
	}
	spec, err := s.Rules.BuildURL(req.URL, rc)
	if err != nil {
		return jsenv.HTTPResponse{}, err
	}
	if req.Method != "" {
		spec.Method = strings.ToUpper(req.Method)
	}
	if req.Body != "" {
		spec.Body = req.Body
	}
	for key, value := range req.Headers {
		spec.Headers[key] = value
	}
	response, err := s.Client.Fetch(requestCtx, netx.Request{
		URL: spec.URL, Method: spec.Method, Body: spec.Body, Headers: spec.Headers,
		Charset: spec.Charset, Retry: spec.Retry,
	})
	if err != nil {
		return jsenv.HTTPResponse{}, err
	}
	headers := map[string]string{}
	for key, values := range response.Header {
		if len(values) > 0 {
			headers[key] = strings.Join(values, ", ")
		}
	}
	return jsenv.HTTPResponse{URL: response.URL, Code: response.Status, Body: response.Body, Header: headers}, nil
}

// fetch builds and executes the request described by a Legado URL rule and
// returns a rule context already pointing at the final response URL.
func (s *Session) fetch(requestCtx context.Context, rawURL, baseURL, key string, page int) (*netx.Response, *rule.Context, error) {
	if strings.TrimSpace(s.Source.MainJS) != "" {
		return nil, nil, &rule.UnsupportedError{Feature: "单文件 JavaScript 书源（mainJs）"}
	}
	rc := s.newRuleContext(requestCtx, baseURL, key, page)
	spec, err := s.Rules.BuildURL(rawURL, rc)
	if err != nil {
		return nil, rc, err
	}
	response, err := s.Client.Fetch(requestCtx, netx.Request{
		URL: spec.URL, Method: spec.Method, Body: spec.Body, Headers: spec.Headers,
		Charset: spec.Charset, Retry: spec.Retry,
	})
	if err != nil {
		return nil, rc, err
	}
	rc.BaseURL = response.URL
	rc.Redirect = response.URL
	return response, rc, nil
}

func (s *Session) FetchAsset(requestCtx context.Context, rawURL, referer string) (*netx.Response, error) {
	headers := map[string]string{}
	if strings.TrimSpace(referer) != "" {
		headers["Referer"] = referer
		headers["Accept"] = "image/avif,image/webp,image/apng,image/*,*/*;q=0.8"
	}
	return s.Client.FetchBinary(requestCtx, netx.Request{
		URL: rawURL, Method: "GET", Headers: headers, Retry: 1,
	})
}

func resolveReference(base, reference string) string {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return ""
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return reference
	}
	if ref.IsAbs() {
		return ref.String()
	}
	if base == "" {
		return reference
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return reference
	}
	return baseURL.ResolveReference(ref).String()
}

func sameURL(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return true
	}
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	ua.Fragment, ub.Fragment = "", ""
	return ua.String() == ub.String()
}

func boolRule(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", "false", "no", "null":
		return false
	default:
		return true
	}
}

func formatName(value string) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	return strings.Trim(value, "\u3000")
}

// classifyError adds stage context while keeping the underlying typed error
// available to callers through errors.As.
func wrapFetchError(stage, sourceURL, pageURL, rawURL string, err error) error {
	if err == nil {
		return nil
	}
	if pageURL == "" {
		pageURL = rawURL
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return stageErr(stage, sourceURL, pageURL, err)
}
